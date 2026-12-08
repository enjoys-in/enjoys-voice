import Srf from 'drachtio-srf';
import crypto from 'crypto';
import { config, verifyWidgetToken } from '@/core';
import type { WidgetTokenClaims } from '@/core';
import { SipStatus, CallStatus, CallDirection, UnreachableReason, CallNotifyEvent, CallNotifyReason } from '@/core/types';
import { DatabaseService, TrunkService, AuditService, DialPlanService, RouteType } from '@/services';
import type { DialResult, ConferenceService, QueueService, RoutingRuleRecord } from '@/services';
import { PushService, RedisFailureStore, insertRecording } from '@/services';
import type { RegistrationStore } from '@/services/registration';
import type { RoutingOrchestrator } from '@/modules/routing';
import { IVRSystem } from './ivr.system';
import { AnchorUnavailableError, connectAnchored, destroyQuietly } from './media/anchored-call';
import { SipAbuseGuard } from './abuse-guard';
import {
  TrunkInboundHandler, TeamsMeetingHandler, ConferenceHandler, QueueHandler, EmergencyHandler, IvrHandler,
  InternalHandler, ExternalHandler, SipUriHandler, WidgetHandler,
  type RouteHandler, type CallContext, type RouteServices,
} from './routes';

export class SipServer {
  private srf: InstanceType<typeof Srf>;
  private connected = false;
  private ivr: IVRSystem | null = null;
  private notifyFn?: (extension: string, event: string, data?: any) => void;
  private dialPlan = new DialPlanService();
  /** SIP rate limiter: tracks REGISTER/INVITE per IP */
  private sipRateMap = new Map<string, { count: number; resetAt: number }>();
  private nextRateSweep = 0;
  private readonly SIP_RATE_LIMIT = config.sip.rateLimit; // per window per IP (env SIP_RATE_LIMIT)
  private readonly SIP_RATE_WINDOW = config.sip.rateWindowMs;
  /** Abuse guard: bans source IPs that repeatedly flood/scan/spoof. */
  private readonly abuse: SipAbuseGuard;

  // ─── Route Handlers (ordered by priority) ────────────
  // The IVR and Internal handlers are also referenced by name so a matching
  // per-user routing rule can dispatch a call straight into them.
  private ivrHandler = new IvrHandler();
  private internalHandler = new InternalHandler();
  private routeHandlers: RouteHandler[] = [
    new TrunkInboundHandler(),
    new WidgetHandler(),
    new TeamsMeetingHandler(),
    new ConferenceHandler(),
    new QueueHandler(),
    new EmergencyHandler(),
    this.ivrHandler,
    this.internalHandler,
    new SipUriHandler(),
    new ExternalHandler(),
  ];

  constructor(
    private db: DatabaseService,
    private trunk: TrunkService,
    private registrationStore: RegistrationStore,
    private audit: AuditService,
    private conference: ConferenceService,
    private queue: QueueService,
    private routing?: RoutingOrchestrator,
    // Mobile push wake-up for the Flutter softphone. Owned here so the INVITE
    // pipeline can wake a backgrounded callee; the HTTP layer reaches it via the
    // `pushService` getter to register/unregister device tokens. Inert unless
    // PUSH_ENABLED=true.
    private readonly push: PushService = new PushService(),
  ) {
    this.srf = new Srf();
    // Pre-bind to avoid allocating new functions on every INVITE
    this.boundRouteToExtension = this.routeToExtension.bind(this);
    this.boundForwardCall = this.forwardCall.bind(this);
    this.boundRouteUnreachable = this.routeUnreachable.bind(this);
    this.boundRouteDoNotDisturb = this.routeDoNotDisturb.bind(this);

    // Abuse guard. Trunk edges and explicitly-trusted IPs are never banned, so
    // a busy provider or office NAT can't lock itself out.
    this.abuse = new SipAbuseGuard({
      threshold: config.sip.banThreshold,
      windowMs: config.sip.banWindowMs,
      banMs: config.sip.banDurationMs,
      firewallCmd: config.sip.firewallCmd,
      isTrusted: (ip) => this.trunk.isFromTrunk(ip) || config.sip.trustedIps.includes(ip),
      store: new RedisFailureStore('sip:abuse'),
    });
  }

  private readonly boundRouteToExtension: RouteServices['routeToExtension'];
  private readonly boundForwardCall: RouteServices['forwardCall'];
  private readonly boundRouteUnreachable: RouteServices['routeUnreachable'];
  private readonly boundRouteDoNotDisturb: RouteServices['routeDoNotDisturb'];

  /** Register a callback to notify users of call events via WebSocket */
  setNotifier(fn: (extension: string, event: string, data?: any) => void): void {
    this.notifyFn = fn;
    this.ivr?.setNotifier(fn);
  }

  /** Check SIP rate limit per source IP. Returns true if allowed. */
  private checkSipRate(ip: string): boolean {
    const now = Date.now();
    if (now >= this.nextRateSweep) this.sweepSipRate(now);
    const entry = this.sipRateMap.get(ip);
    if (!entry || now > entry.resetAt) {
      this.sipRateMap.set(ip, { count: 1, resetAt: now + this.SIP_RATE_WINDOW });
      return true;
    }
    entry.count++;
    return entry.count <= this.SIP_RATE_LIMIT;
  }

  /** Drop expired windows so IPs that stop sending (scanners) don't accumulate. */
  private sweepSipRate(now: number): void {
    for (const [ip, entry] of this.sipRateMap) {
      if (now > entry.resetAt) this.sipRateMap.delete(ip);
    }
    this.nextRateSweep = now + this.SIP_RATE_WINDOW;
  }

  async start(): Promise<void> {
    this.registerHandlers();

    this.srf.connect({
      ...config.drachtio,
      // Raw SIP wire traces are very noisy; only emit them when explicitly
      // debugging drachtio (DRACHTIO_DEBUG=true).
      ...(process.env.DRACHTIO_DEBUG === 'true'
        ? { logger: (message: string) => console.log(`📡 [Drachtio]: ${message}`) }
        : {}),
    });

    this.srf.on('connect', (_err: any, hp: string) => {
      this.connected = true;
      console.log(`✅ SIP: Connected to drachtio (${hp})`);
      console.log(`   Registered handlers: register, invite, options, info, message`);
      // Defer IVR init to next tick to avoid blocking the connect handler
      setTimeout(() => this.initIvr(), 500);
    });

    this.srf.on('error', (err: any) => {
      this.connected = false;
      console.warn('⚠️ SIP: Drachtio unavailable:', err?.message || err);
    });
  }

  get isConnected(): boolean {
    return this.connected;
  }

  /** Mobile push registry — the HTTP layer registers/unregisters device tokens. */
  get pushService(): PushService {
    return this.push;
  }

  get ivrSystem(): IVRSystem | null {
    return this.ivr;
  }

  // ─── IVR ─────────────────────────────────────────────

  private async initIvr(): Promise<void> {
    if (!config.ivr.enabled || this.ivr) return;

    console.log('🔄 IVR: Connecting to FreeSWITCH...');
    this.ivr = new IVRSystem(this.srf, this.db, undefined, this.routing);
    if (this.notifyFn) this.ivr.setNotifier(this.notifyFn);
    this.conference.attachMedia(this.ivr);
    this.ivr.setConferenceService(this.conference);
    const ok = await this.ivr.initialize();
    if (ok) {
      console.log('🎙️ IVR: Ready');
      this.ivr.startBackgroundJobs();
    } else {
      console.warn('⚠️ IVR: Not available (media features disabled)');
    }
  }

  // ─── SIP Method Handlers ─────────────────────────────

  private registerHandlers(): void {
    this.handleRegister();
    this.handleInvite();
    this.handleOther();
  }

  private handleRegister(): void {
    this.srf.register(async (req: Srf.SrfRequest, res: Srf.SrfResponse) => {
      try {
        const ip = req.source_address;
        // Banned source → refuse instantly, before any rate accounting or lookup.
        if (await this.abuse.isBanned(ip)) {
          res.send(SipStatus.Forbidden);
          return;
        }
        if (!this.checkSipRate(ip)) {
          void this.abuse.recordOffense(ip, 'register_flood');
          res.send(SipStatus.RateLimited);
          return;
        }

        const fromHeader = req.get('From') || req.get('from') || '';
        const toHeader = req.get('To') || req.get('to') || '';
        const contact = req.get('Contact') || '';
        const expiresHeader = req.get('Expires');

        console.log(`📋 SIP REGISTER raw: From="${fromHeader}" To="${toHeader}" Contact="${contact}" Expires="${expiresHeader}"`);

        const fromMatch = fromHeader.match(/sip:([^@>]+)@/);
        const toMatch = toHeader.match(/sip:([^@>]+)@/);
        const username = fromMatch?.[1] || toMatch?.[1] || req.callingNumber || 'unknown';
        const expires = parseInt(expiresHeader || '3600', 10);

        console.log(`📋 SIP REGISTER: user=${username} expires=${expires}`);

        const user = this.db.getUser(username);
        if (!user) {
          console.log(`❌ SIP REGISTER: Unknown user "${username}" (available: ${this.db.getUsers().map(u => u.extension).join(',')})`);
          // Credential scanning — count it toward an IP ban.
          void this.abuse.recordOffense(ip, 'unknown_register');
          res.send(SipStatus.Forbidden);
          return;
        }

        if (expires === 0) {
          await this.registrationStore.unregister(user.extension);
          this.db.unregisterUser(user.extension);
          this.audit.log('unregister', user.extension, { contact }, req.source_address);
          res.send(SipStatus.OK, { headers: { 'Contact': contact, 'Expires': '0' } });
          console.log(`🔴 SIP: ${user.name} unregistered`);
          // Reflect the agent going offline in any queues they belong to.
          this.queue.syncPresence();
        } else {
          const source = {
            address: req.source_address,
            port: req.source_port,
            protocol: req.protocol,
          };
          await this.registrationStore.register(user.extension, { contact, expires, source });
          this.db.registerUser(user.extension, contact, expires, undefined, source);
          this.audit.log('register', user.extension, { contact, source }, req.source_address);
          res.send(SipStatus.OK, { headers: { 'Contact': contact, 'Expires': expires.toString() } });
          // A valid registration clears this IP's offense tally so a real user
          // behind a shared NAT isn't punished for a scanner on the same address.
          void this.abuse.recordSuccess(ip);

          // Refresh this user's blocking/forwarding/PSTN detail from Postgres so
          // routing reflects any dashboard changes. Fire-and-forget: the 200 OK
          // is already sent and startup hydration provides a baseline, so a DB
          // hiccup here must not fail the registration.
          void this.db.hydrateUserDetail(user.extension).catch((err: any) =>
            console.warn(`⚠️  detail refresh failed for ${user.extension}: ${err?.message}`),
          );
          // Reflect the agent coming online in any queues they belong to.
          this.queue.syncPresence();
        }
      } catch (err: any) {
        console.error('❌ SIP REGISTER error:', err.message, err.stack);
        res.send(SipStatus.ServerError);
      }
    });
  }

  private handleInvite(): void {
    console.log('📋 SIP: INVITE handler registered');
    this.srf.invite(async (req: any, res: any) => {
      const ip = req.source_address;
      try {
        // Banned source → refuse instantly, before any rate accounting, routing,
        // DB lookup, or call-history write.
        if (await this.abuse.isBanned(ip)) {
          res.send(SipStatus.Forbidden);
          return;
        }
        if (!this.checkSipRate(ip)) {
          void this.abuse.recordOffense(ip, 'invite_flood');
          res.send(SipStatus.RateLimited);
          return;
        }

        const calledMatch = req.uri?.match(/sip:([^@]+)/);
        const calledNumber = calledMatch ? calledMatch[1] : req.calledNumber;

        // ─── Widget capability token ─────────────────────────────────────
        // The embeddable click-to-call widget can't be a registered SIP user,
        // so it instead carries a short-lived capability token (minted by
        // POST /api/n/widget/session) in the X-Widget-Token header. A valid
        // token authorizes this call: it bypasses the registered-caller
        // legitimacy screen below, and the WidgetHandler later pins the call to
        // exactly the destination + caller-ID the token was issued for.
        const widgetClaims = this.parseWidgetToken(req);

        // The widget dials as a guest SIP user ("widget"); its AUTHORITATIVE
        // caller identity is the key's caller-ID (always the key owner's own
        // extension) carried in the signed token. Attribute the call to it so
        // the callee, call history and voicemail all show the owner's extension
        // rather than the guest placeholder From — and a tampered widget can't
        // present some other number on an internal call.
        const callingNumber = widgetClaims?.callerId || req.callingNumber || 'unknown';

        // ─── Anti-spoof / anti-scan screen ───────────────────────────────
        // Decide if this INVITE is even worth processing BEFORE we create a
        // call-history row. Inbound trunk calls, calls to a known extension, and
        // a registered user dialing out are legitimate; everything else (a
        // 16-digit garbage destination, a spoofed From for an unregistered
        // extension trying to use our trunk, etc.) is a probe → fast 403, an
        // offense toward an IP ban, and NO "missed call" left behind.
        const fromTrunk = this.trunk.isFromTrunk(ip);
        // An INVITE whose Request-URI host is an approved external SIP peer is an
        // outbound SIP-to-SIP call; otherwise fall back to the normal in-domain
        // (user-part) dial-plan resolution. resolveExternalSip returns null when
        // no peer matches, so default deployments (no SIP_PEERS) are unaffected.
        let route = this.dialPlan.resolveExternalSip(req.uri) ?? this.dialPlan.resolve(calledNumber);
        // An extension that has an ENABLED IVR flow (created in the flow builder,
        // e.g. an auto-attendant on 6002) but is NOT a provisioned SIP user must
        // enter the IVR. Without this it resolves as an unknown internal
        // extension and the anti-spoof screen below rejects it as
        // "not routable/spoofed". The IVR_PATTERN only covers 5000 + toll-free,
        // so dynamically-authored flow extensions need this dynamic check.
        if (
          route.type === RouteType.Internal &&
          !this.db.getUser(route.target) &&
          this.db.isIvrFlowExtension(route.target)
        ) {
          route = { ...route, type: RouteType.IVR };
        }
        if (!fromTrunk && !widgetClaims && !this.isInviteLegitimate(route, callingNumber)) {
          void this.abuse.recordOffense(ip, `unroutable:${route.type}`);
          console.warn(`🚫 Rejected INVITE ${callingNumber} → ${calledNumber} (${route.type}, src ${ip}) — not routable/spoofed`);
          this.audit.log('call_blocked', callingNumber, {
            to: calledNumber, reason: 'unroutable_or_spoofed', route: route.type,
          }, ip);
          res.send(SipStatus.Forbidden);
          return;
        }

        const callId = crypto.randomUUID();
        console.log(`📞 SIP INVITE: ${callingNumber} → ${calledNumber}`);

        this.db.logCall({
          id: callId, from: callingNumber, to: calledNumber,
          fromName: this.resolveCallerName(calledNumber, callingNumber, req.callingName),
          status: CallStatus.Ringing, direction: CallDirection.Inbound, startTime: new Date().toISOString(),
        });
        this.audit.log('call_start', callingNumber, { to: calledNumber, callId }, ip);

        const ctx: CallContext = { req, res, calledNumber, callingNumber, callId, widget: widgetClaims };
        const services: RouteServices = {
          srf: this.srf,
          db: this.db,
          trunk: this.trunk,
          audit: this.audit,
          ivr: this.ivr,
          conference: this.conference,
          queue: this.queue,
          notifyFn: this.notifyFn,
          routing: this.routing,
          routeToExtension: this.boundRouteToExtension,
          forwardCall: this.boundForwardCall,
          routeUnreachable: this.boundRouteUnreachable,
          routeDoNotDisturb: this.boundRouteDoNotDisturb,
        };

        // ─── Per-user routing rules (self-service) ──────────────────────
        // A user can route the inbound calls reaching them (their own extension
        // or a DID) to one of their own IVR flows, another extension, a PSTN
        // number, or voicemail. A matching enabled rule overrides the default
        // dial-plan / DID behavior, so it is consulted before the trunk-inbound
        // and dial-plan handlers. Widget calls are exempt: their destination is
        // already pinned by the capability token. Lookups are cached in memory
        // (negative cache too) so most calls — which have no override — don't
        // hit Postgres.
        if (!widgetClaims) {
          const routingRule = await this.db.getRoutingRule(calledNumber);
          if (routingRule) {
            console.log(`🧭 Routing rule: ${calledNumber} → ${routingRule.destinationType}${routingRule.destinationValue ? `:${routingRule.destinationValue}` : ''} (owner ${routingRule.ownerExtension})`);
            this.audit.log('call_routed', callingNumber, {
              to: calledNumber, callId,
              destinationType: routingRule.destinationType,
              destinationValue: routingRule.destinationValue || routingRule.ownerExtension,
            }, ip);
            if (await this.dispatchRoutingRule(ctx, services, routingRule)) return;
          }
        }

        // ─── Mobile push wake-up ────────────────────────────────────────
        // If the call targets a real internal extension whose softphone may be
        // backgrounded/asleep, fire a high-priority push so the device wakes and
        // raises its native incoming-call UI. By default we only push when the
        // callee is NOT currently SIP-registered (no live WS = needs waking);
        // PUSH_ALWAYS=true pushes regardless. Fully inert unless PUSH_ENABLED.
        // Fire-and-forget so it never delays the INVITE pipeline.
        if (this.push.enabled && !widgetClaims) {
          const callee = this.db.getUser(calledNumber);
          if (callee && (config.push.always || !this.db.isRegistered(calledNumber))) {
            const fromName = this.resolveCallerName(calledNumber, callingNumber, req.callingName);
            void this.push.sendIncomingCall(calledNumber, {
              callId, from: callingNumber, fromName, to: calledNumber,
            });
          }
        }

        // Try trunk inbound first (before dial plan)
        if (await this.routeHandlers[0].handle(ctx, services)) return;

        console.log(`🗺️ Dial plan: ${calledNumber} → ${route.type} (${route.normalizedNumber})`);
        // Try each handler in priority order (skip trunk inbound already tried)
        for (let i = 1; i < this.routeHandlers.length; i++) {
          if (await this.routeHandlers[i].handle(ctx, services, route)) return;
        }

        // No route matched
        res.send(SipStatus.TemporarilyUnavailable);
        this.db.updateCall(callId, { status: CallStatus.Missed });
      } catch (err: any) {
        console.error('❌ SIP INVITE handler error:', err.message, err.stack);
        if (!res.finalResponseSent) res.send(SipStatus.ServerError);
      }
    });
  }

  /**
   * Apply a matched per-user routing rule to an inbound call, overriding the
   * default dial-plan / DID behavior. Returns true when the call was handled
   * (the INVITE pipeline should stop), false when the rule couldn't be applied
   * and normal routing should continue.
   */
  private async dispatchRoutingRule(
    ctx: CallContext, services: RouteServices, rule: RoutingRuleRecord,
  ): Promise<boolean> {
    switch (rule.destinationType) {
      case RouteType.IVR: {
        // Route into the matching IVR flow by its entry extension.
        const route: DialResult = {
          type: RouteType.IVR,
          target: rule.destinationValue,
          originalNumber: ctx.calledNumber,
          normalizedNumber: rule.destinationValue,
        };
        return this.ivrHandler.handle(ctx, services, route);
      }
      case 'extension': {
        // Ring another internal extension, reusing the internal handler so the
        // schedule gate, DND and offline-fallback chain all still apply.
        const route: DialResult = {
          type: RouteType.Internal,
          target: rule.destinationValue,
          originalNumber: ctx.calledNumber,
          normalizedNumber: rule.destinationValue,
        };
        return this.internalHandler.handle(ctx, services, route);
      }
      case 'pstn': {
        // Forward out to a PSTN number. We bypass the external handler (whose
        // toll-fraud gate requires a registered caller) because this forward is
        // the rule owner's own explicit, authorized configuration.
        if (!this.trunk.isEnabled) {
          if (!ctx.res.finalResponseSent) ctx.res.send(SipStatus.TemporarilyUnavailable);
          this.db.updateCall(ctx.callId, { status: CallStatus.Missed });
          return true;
        }
        const target = this.dialPlan.resolve(rule.destinationValue).normalizedNumber;
        console.log(`🧭 Routing → PSTN ${target} (rule owner ${rule.ownerExtension})`);
        const ok = await this.trunk.routeCall(this.srf, ctx.req, ctx.res, target);
        this.db.updateCall(ctx.callId, { status: ok ? CallStatus.Answered : CallStatus.Failed });
        return true;
      }
      case 'voicemail': {
        // Send the caller straight to the rule owner's voicemail.
        if (config.voicemail.enabled && this.ivr) {
          const fromName = this.resolveCallerName(rule.ownerExtension, ctx.callingNumber, ctx.req.callingName);
          const saved = await this.ivr.recordVoicemail(ctx.req, ctx.res, rule.ownerExtension, ctx.callingNumber, fromName);
          this.db.updateCall(ctx.callId, { status: saved ? CallStatus.Voicemail : CallStatus.Missed });
        } else {
          if (!ctx.res.finalResponseSent) ctx.res.send(SipStatus.TemporarilyUnavailable);
          this.db.updateCall(ctx.callId, { status: CallStatus.Missed });
        }
        return true;
      }
      default:
        return false;
    }
  }

  /**
   * Read and verify the X-Widget-Token capability token from an INVITE, if
   * present. Returns the claims on success, or undefined when the header is
   * absent or the token is invalid/expired — in which case the call falls
   * through to the normal legitimacy screen and is refused like any other
   * unregistered caller.
   */
  private parseWidgetToken(req: any): WidgetTokenClaims | undefined {
    const raw =
      (typeof req.get === 'function' ? req.get('X-Widget-Token') : '') ||
      req.headers?.['x-widget-token'] ||
      '';
    const token = String(raw).trim();
    if (!token) return undefined;
    return verifyWidgetToken(token) ?? undefined;
  }

  /**
   * Pre-routing legitimacy screen for a non-trunk INVITE. Returns false for
   * probes/spoofs so they can be refused before any call record is written:
   *  - Internal  → must target a KNOWN extension (registered or known-offline).
   *  - External  → caller must be one of OUR registered extensions (same rule
   *                the toll-fraud gate enforces); a spoofed From for an unknown
   *                extension trying to reach the PSTN trunk is refused here.
   *  - IVR/Emergency → always allowed.
   */
  private isInviteLegitimate(route: DialResult, caller: string): boolean {
    switch (route.type) {
      case RouteType.Internal:
        return !!this.db.getUser(route.target);
      case RouteType.External:
        return this.db.isRegistered(caller);
      case RouteType.SipUri:
        return this.db.isRegistered(caller);
      case RouteType.Conference:
        return this.db.isRegistered(caller);
      case RouteType.Queue:
        return this.db.isRegistered(caller);
      case RouteType.IVR:
      case RouteType.Emergency:
        return true;
      default:
        return false;
    }
  }

  /**
   * Resolve the display name for an inbound caller as seen by `calleeExt`: a
   * known internal user's name, else the callee's own saved contact name for
   * that number (caller-ID enrichment from their personal contacts), else the
   * SIP From display name, else the raw number.
   */
  private resolveCallerName(calleeExt: string, callingNumber: string, callingName?: string): string {
    return (
      this.db.getUser(callingNumber)?.name ||
      this.db.lookupContactName(calleeExt, callingNumber) ||
      callingName ||
      callingNumber
    );
  }

  /** Local extensions party to this call that have opted into recording. */
  private recordingOwners(callingNumber: string, calledExt: string): string[] {
    const owners: string[] = [];
    if (this.db.getUser(callingNumber)?.recordingEnabled) owners.push(callingNumber);
    if (this.db.getUser(calledExt)?.recordingEnabled) owners.push(calledExt);
    return owners;
  }

  /**
   * Media-anchor a registered-callee call through FreeSWITCH and record the
   * bridged session. The caller is answered onto an FS endpoint (A-leg), a 3pcc
   * endpoint dials the callee (B-leg), the two are bridged and `recordSession`
   * captures both legs. A `recordings` row is persisted per opted-in party on
   * teardown so it appears in their playback list.
   *
   * Returns true when it took over the call (answered on FS), false ONLY when it
   * couldn't start (no media server) so the caller can fall back to the fast
   * relay B2BUA. NOTE: once the A-leg is answered we can't fall back; a callee
   * decline/failure here just tears down (recorded calls don't run the offline
   * fallback chain). Recording is opt-in, so this path never affects other calls.
   */
  private async recordedBridge(
    req: any, res: any, contactUri: string, callId: string,
    callingNumber: string, calledExt: string, owners: string[],
  ): Promise<boolean> {
    const ms = this.ivr?.mediaServer;
    if (!ms) return false; // no media server → caller falls back to relay B2BUA

    let aLeg: any, bLeg: any, uac: any, dialog: any, torndown = false;
    const teardown = () => {
      if (torndown) return;
      torndown = true;
      try { uac?.destroy?.(); } catch { /* noop */ }
      try { bLeg?.destroy?.(); } catch { /* noop */ }
      try { aLeg?.destroy?.(); } catch { /* noop */ }
      try { dialog?.destroy?.(); } catch { /* noop */ }
    };

    const startTime = Date.now();
    const filename = `call-${callId}.wav`;
    const fsPath = `${config.callRecording.fsDir}/${filename}`;
    const hostPath = `${config.callRecording.hostDir}/${filename}`;

    try {
      this.notifyFn?.(callingNumber, CallNotifyEvent.Ringing, { target: calledExt, callId });
      // A-leg: answer the caller onto FreeSWITCH (handles WebRTC DTLS-SRTP).
      ({ endpoint: aLeg, dialog } = await ms.connectCaller(req, res));
      // B-leg: a 3pcc endpoint offers to the callee; dial their contact, then
      // point FS at the answer.
      bLeg = await ms.createEndpoint();
      uac = await this.srf.createUAC(contactUri, { localSdp: bLeg.local.sdp || '' });
      await bLeg.modify(uac.remote?.sdp || '');
      // Record the bridged session (both legs) to the shared recordings volume.
      await aLeg.recordSession(fsPath).catch((err: any) => console.warn(`⚠️  record start failed: ${err?.message}`));

      const onDestroy = () => {
        const duration = Math.max(0, Math.round((Date.now() - startTime) / 1000));
        this.db.updateCall(callId, { status: CallStatus.Ended, endTime: new Date().toISOString(), duration });
        this.audit.log('call_ended', callingNumber, { to: calledExt, callId, recorded: true });
        // One recordings row per opted-in local party (best-effort).
        for (const owner of owners) {
          void insertRecording({ extension: owner, callId, filename, duration, path: hostPath })
            .catch((err) => console.warn(`⚠️  record persist failed: ${err?.message}`));
        }
        teardown();
      };
      uac.on('destroy', onDestroy);
      dialog.on('destroy', onDestroy);
      bLeg.on('destroy', onDestroy);
      aLeg.on('destroy', onDestroy);

      await aLeg.bridge(bLeg);
      console.log(`✅ Recorded call connected: ${callingNumber} → ${calledExt}`);
      this.notifyFn?.(callingNumber, CallNotifyEvent.Answered, { target: calledExt, callId });
      this.audit.log('call_answered', callingNumber, { to: calledExt, callId });
      this.db.updateCall(callId, { status: CallStatus.Answered });
      return true;
    } catch (err: any) {
      console.error(`❌ Recorded bridge failed (${callingNumber} → ${calledExt}): ${err?.message}`);
      this.db.updateCall(callId, { status: CallStatus.Missed });
      teardown();
      // If FS already answered the caller, the INVITE is consumed → handled here.
      // Otherwise res is still open, so return false to fall back to the relay.
      return res.finalResponseSent;
    }
  }

  private handleOther(): void {
    this.srf.options((_req: any, res: any) => res.send(SipStatus.OK));
    this.srf.info((_req: any, res: any) => res.send(SipStatus.OK));
    this.srf.on('cancel', () => console.log('❌ SIP: Call cancelled'));
    this.srf.message((req: any, res: any) => {
      console.log('📨 SIP MESSAGE:', req.body);
      res.send(SipStatus.OK);
    });
    // Catch unhandled SIP requests for debugging
    (this.srf as any).on('unhandledRequest', (req: any) => {
      console.warn(`⚠️ SIP: Unhandled ${req.method} from ${req.source_address}`);
    });
  }

  // ─── Helpers ─────────────────────────────────────────

  private async routeToExtension(req: any, res: any, contact: string, callId: string): Promise<void> {
    const calledMatch = req.uri?.match(/sip:([^@]+)/);
    const calledExt = calledMatch ? calledMatch[1] : '';
    const callingNumber = req.callingNumber || 'unknown';

    // ─── Block check ───────────────────────────────────
    if (this.db.isBlocked(calledExt, callingNumber)) {
      console.log(`🚫 Blocked: ${callingNumber} → ${calledExt}`);
      this.notifyFn?.(callingNumber, CallNotifyEvent.Declined, { reason: CallNotifyReason.Blocked, callId });
      this.db.updateCall(callId, { status: CallStatus.Missed });
      res.send(SipStatus.Decline, 'Decline');
      return;
    }

    // Get full registration (need source for WS routing)
    const reg = this.db.getRegistration(calledExt);

    // Extract the SIP URI from the contact header
    const contactUriMatch = contact.match(/<([^>]+)>/);
    const contactUri = contactUriMatch ? contactUriMatch[1] : contact;

    console.log(`📞 Routing call via B2BUA:`);
    console.log(`   Called: ${calledExt}`);
    console.log(`   Contact URI: ${contactUri}`);
    if (reg?.source) console.log(`   Source: ${reg.source.protocol}/${reg.source.address}:${reg.source.port}`);

    // Notify caller that the call is ringing (UI plays caller tune)
    this.notifyFn?.(callingNumber, CallNotifyEvent.Ringing, { target: calledExt, callId });

    const b2bOpts: any = {
      proxyRequestHeaders: ['to', 'from', 'cseq', 'max-forwards', 'content-type'],
      proxyResponseHeaders: ['contact', 'allow', 'supported'],
      noAck: false,
      timeout: 15000,
      // Do NOT relay the callee's failure response straight to the caller. We
      // want to keep the caller's INVITE open so that on busy/no-answer/offline
      // /stale-registration (e.g. a 410 Gone) we can run the fallback chain
      // (forward → PSTN → voicemail → "unavailable" announcement) instead of
      // the caller just hearing an error.
      passFailure: false,
    };

    // drachtio-server internally maps .invalid Contact URIs to the WebSocket
    // connection established during REGISTER. Pass Contact URI directly.
    console.log(`   Sending INVITE to: ${contactUri}`);

    // Recorded calls: when a party has opted into recording (and capture is
    // globally enabled), media-anchor the call through FreeSWITCH so the bridged
    // audio can be recorded. Opt-in per user (default off), so normal calls are
    // untouched. If the media server isn't available the recorded bridge returns
    // false and we fall through to the fast relay B2BUA below.
    if (config.callRecording.enabled) {
      const owners = this.recordingOwners(callingNumber, calledExt);
      if (owners.length > 0 && await this.recordedBridge(req, res, contactUri, callId, callingNumber, calledExt, owners)) {
        return;
      }
    }

    try {
      // Ring the callee (15s no-answer timeout) and connect both legs.
      const { uas, uac } = await this.connectCallLegs(req, res, contactUri, b2bOpts, callingNumber, calledExt);

      console.log(`✅ Call connected: ${callingNumber} → ${calledExt}`);
      this.notifyFn?.(callingNumber, CallNotifyEvent.Answered, { target: calledExt, callId });
      this.audit.log('call_answered', callingNumber, { to: calledExt, callId });

      const onDestroy = () => {
        this.db.updateCall(callId, { status: CallStatus.Ended, endTime: new Date().toISOString() });
        this.audit.log('call_ended', callingNumber, { to: calledExt, callId });
      };
      uas.on('destroy', () => { destroyQuietly(uac); onDestroy(); });
      uac.on('destroy', () => { destroyQuietly(uas); onDestroy(); });

      this.db.updateCall(callId, { status: CallStatus.Answered });
    } catch (err: any) {
      const status = err.status || 0;
      const forwarding = this.db.getForwarding(calledExt);

      if (status === SipStatus.BusyHere || status === SipStatus.Decline) {
        // Declined / Busy
        console.log(`📵 Call declined/busy: ${status}`);
        this.audit.log('call_declined', callingNumber, { to: calledExt, callId, status });
        if (forwarding.busy) {
          console.log(`↪️ Forwarding on busy to ${forwarding.busy}`);
          await this.forwardCall(req, res, forwarding.busy, callId, callingNumber);
        } else {
          // No busy-forward rule: play a "currently busy" status tone. Voicemail
          // is intentionally NOT offered here — the device WAS reachable, the
          // callee just declined (voicemail is gated to the offline path only).
          this.notifyFn?.(callingNumber, CallNotifyEvent.Declined, { reason: CallNotifyReason.Busy, callId });
          await this.routeUnreachable(req, res, calledExt, callId, callingNumber, UnreachableReason.Busy);
        }
      } else if (status === SipStatus.RequestTimeout || err.message?.includes('timeout')) {
        // No answer (timeout)
        console.log(`📵 No answer (timeout): ${calledExt}`);
        if (forwarding.noAnswer) {
          console.log(`↪️ Forwarding on no-answer to ${forwarding.noAnswer}`);
          await this.forwardCall(req, res, forwarding.noAnswer, callId, callingNumber);
        } else {
          // No no-answer forward rule: play a "not answering" status tone and
          // record the call as missed. Voicemail is gated to the offline path
          // only, so an unanswered (but reachable) device does NOT go to VM.
          this.notifyFn?.(callingNumber, CallNotifyEvent.NoAnswer, { callId });
          await this.routeUnreachable(req, res, calledExt, callId, callingNumber, UnreachableReason.NoAnswer);
        }
      } else if (status === SipStatus.RequestTerminated) {
        // Caller cancelled
        console.log(`📵 Call cancelled by caller`);
        this.db.updateCall(callId, { status: CallStatus.Missed });
      } else if (
        status === SipStatus.TemporarilyUnavailable ||  // 480
        status === SipStatus.Gone ||                     // 410 — stale registration
        status === SipStatus.NotFound ||                 // 404
        status === SipStatus.ServiceUnavailable ||       // 503
        status === SipStatus.ServerError ||              // 500
        status === 0                                     // transport failure / no response
      ) {
        // Callee can't be reached on their registered device: offline, or a
        // stale registration whose transport is gone (the 410 "Gone" case).
        // Run the shared offline fallback chain (forward → PSTN → voicemail →
        // "unavailable" announcement) and record the call as missed so it shows
        // up in the callee's recents when they next log in.
        console.log(`📵 Callee unreachable (status ${status || 'transport'}): ${calledExt}`);
        if (status >= 500 || status === 0) console.error('❌ B2BUA error:', err.message || err);
        await this.routeUnreachable(req, res, calledExt, callId, callingNumber);
      } else {
        // Genuinely unexpected SIP status (e.g. auth / negotiation failure).
        console.error('❌ Call routing failed:', err.message || err);
        console.error('❌ Full error:', JSON.stringify(err, Object.getOwnPropertyNames(err), 2));
        if (err.status) console.error(`❌ SIP response status: ${err.status}`);
        this.audit.log('call_failed', callingNumber, { to: calledExt, callId, error: err.message });
        this.notifyFn?.(callingNumber, CallNotifyEvent.Failed, { reason: CallNotifyReason.Error, callId });
        this.db.updateCall(callId, { status: CallStatus.Missed });
        if (!res.finalResponseSent) res.send(SipStatus.ServiceUnavailable);
      }
    }
  }

  /**
   * Ring the callee and connect both legs. With ANCHOR_INTERNAL_CALLS the audio
   * flows through FreeSWITCH (falling back to direct media when the media
   * server is unavailable); otherwise a plain B2BUA with direct media. Either
   * way the caller's INVITE stays open until the callee answers, and failures
   * carry the callee's SIP status for the fallback chain.
   */
  private async connectCallLegs(
    req: any, res: any, contactUri: string, b2bOpts: any, callingNumber: string, calledExt: string,
  ): Promise<{ uas: Srf.Dialog; uac: Srf.Dialog }> {
    if (config.sip.anchorInternalCalls && this.ivr) {
      const ms = await this.ivr.mediaServer();
      if (ms) {
        try {
          const domain = config.server.domain;
          const name = String(req.callingName || this.db.getUser(callingNumber)?.name || '').replace(/"/g, '');
          const call = await connectAnchored(this.srf, ms, req, res, contactUri, {
            from: `${name ? `"${name}" ` : ''}<sip:${callingNumber}@${domain}>`,
            to: `<sip:${calledExt}@${domain}>`,
            timeoutMs: b2bOpts.timeout,
          });
          console.log(`🎚️ Anchored through FreeSWITCH: ${callingNumber} → ${calledExt}`);
          return call;
        } catch (err) {
          if (!(err instanceof AnchorUnavailableError)) throw err;
          console.warn(`⚠️ Anchoring unavailable (${err.message}) — using direct media`);
        }
      }
    }
    return this.srf.createB2BUA(req, res, contactUri, b2bOpts);
  }

  /**
   * Last-resort handling when the callee can't be reached on their registered
   * device — they never registered (offline) or the registration is stale and
   * the device is gone (a 410 "Gone" / transport failure). Tries, in order:
   *   1. the user's PSTN mobile (if they have one and the trunk is up),
   *   2. forward-on-unavailable to another extension (if configured),
   *   3. voicemail — ONLY when `reason === UnreachableReason.Offline` (gated so
   *      a busy/decline or no-answer never drops the caller into voicemail),
   *   4. a reason-specific spoken status tone (busy / no-answer / unavailable),
   *   5. a plain SIP 480 when no media server is available.
   * `reason` distinguishes a genuinely OFFLINE callee (full chain incl. VM) from
   * a reachable device that was busy/declined or rang out (tone only, recorded
   * `missed`). The call is recorded `unreachable` when offline, `missed` for
   * busy/no-answer, `voicemail` when a message was left, or `answered` when PSTN
   * picked up — so it surfaces in the callee's recents. Relies on the caller's
   * INVITE still being open (b2bOpts.passFailure = false) so VM/tone can answer it.
   */
  private async routeUnreachable(
    req: any, res: any, calledExt: string, callId: string, callingNumber: string,
    reason: UnreachableReason = UnreachableReason.Offline,
  ): Promise<void> {
    const targetUser = this.db.getUser(calledExt);

    // 1) PSTN fallback: ring the user's mobile if they have one + trunk is up.
    if (targetUser?.mobile && this.trunk.isEnabled) {
      console.log(`📱 ${calledExt} unreachable → PSTN mobile ${targetUser.mobile}`);
      const ok = await this.trunk.routeCall(this.srf, req, res, targetUser.mobile);
      this.db.updateCall(callId, { status: ok ? CallStatus.Answered : CallStatus.Unreachable });
      if (!ok) this.notifyFn?.(callingNumber, CallNotifyEvent.Unavailable, { target: calledExt, reason: CallNotifyReason.PstnFailed, callId });
      return;
    }

    // 2) Forward-on-unavailable to another extension, if configured.
    const forwarding = this.db.getForwarding(calledExt);
    if (forwarding.unavailable) {
      console.log(`↪️ ${calledExt} unreachable → forwarding to ${forwarding.unavailable}`);
      await this.forwardCall(req, res, forwarding.unavailable, callId, callingNumber);
      return;
    }

    // 3) Voicemail — ONLY when the callee is genuinely OFFLINE. On a busy/decline
    //    or no-answer the device WAS reachable (the callee just declined or let it
    //    ring out), so we skip voicemail and play a spoken status tone instead.
    if (reason === UnreachableReason.Offline && config.voicemail.enabled && this.ivr) {
      console.log(`📭 ${calledExt} offline → voicemail`);
      const fromName = this.resolveCallerName(calledExt, callingNumber, req.callingName);
      const saved = await this.ivr.recordVoicemail(req, res, calledExt, callingNumber, fromName);
      // A left message is its own outcome (`voicemail`), not `answered` — the
      // callee never picked up. If nothing was recorded it's `unreachable`.
      this.db.updateCall(callId, { status: saved ? CallStatus.Voicemail : CallStatus.Unreachable });
      this.notifyFn?.(callingNumber, CallNotifyEvent.Unavailable, { target: calledExt, reason: CallNotifyReason.Voicemail, callId });
      return;
    }

    // 4) Spoken announcement: a reason-specific status tone, then hang up.
    //    busy → "currently busy"; no-answer → "not answering"; offline →
    //    the default "not available right now" message.
    if (this.ivr) {
      const message =
        reason === UnreachableReason.Busy
          ? 'The person you are trying to reach is currently busy. Please try again later.'
          : reason === UnreachableReason.NoAnswer
            ? 'The person you are trying to reach is not answering. Please try again later.'
            : undefined;
      console.log(`📢 ${calledExt} ${reason} → status announcement`);
      await this.ivr.playUnavailable(req, res, message);
      this.db.updateCall(callId, { status: reason === UnreachableReason.Offline ? CallStatus.Unreachable : CallStatus.Missed });
      this.notifyFn?.(callingNumber, CallNotifyEvent.Unavailable, { target: calledExt, reason, callId });
      return;
    }

    // 5) No media server → plain SIP failure. Still record the call.
    console.log(`📴 ${calledExt} ${reason} → no media; sending 480`);
    this.notifyFn?.(callingNumber, CallNotifyEvent.Unavailable, { target: calledExt, reason, callId });
    this.db.updateCall(callId, { status: reason === UnreachableReason.Offline ? CallStatus.Unreachable : CallStatus.Missed });
    if (!res.finalResponseSent) {
      res.send(SipStatus.TemporarilyUnavailable, 'User Unavailable', {
        headers: { 'Reason': 'SIP;cause=480;text="User is unreachable"' },
      });
    }
  }

  /**
   * Do Not Disturb: the target IS registered but has DND switched on, so we do
   * NOT ring their device. Send the caller straight to voicemail (so they can
   * still leave a message); when voicemail is off, return a silent SIP 480.
   * This is intentional silence — distinct from `routeUnreachable`, which runs
   * the PSTN/forward/announce fallback chain for a genuinely offline user.
   */
  private async routeDoNotDisturb(
    req: any, res: any, calledExt: string, callId: string, callingNumber: string,
  ): Promise<void> {
    // Voicemail: let the caller leave a message even though the device is silent.
    if (config.voicemail.enabled && this.ivr) {
      console.log(`🔕 ${calledExt} on DND → voicemail`);
      const fromName = this.resolveCallerName(calledExt, callingNumber, req.callingName);
      const saved = await this.ivr.recordVoicemail(req, res, calledExt, callingNumber, fromName);
      this.db.updateCall(callId, { status: saved ? CallStatus.Voicemail : CallStatus.Missed });
      this.notifyFn?.(callingNumber, CallNotifyEvent.Unavailable, { target: calledExt, reason: CallNotifyReason.Dnd, callId });
      return;
    }

    // No voicemail → silent rejection. Record as missed for the callee's recents.
    console.log(`🔕 ${calledExt} on DND → no voicemail; sending 480`);
    this.notifyFn?.(callingNumber, CallNotifyEvent.Unavailable, { target: calledExt, reason: CallNotifyReason.Dnd, callId });
    this.db.updateCall(callId, { status: CallStatus.Missed });
    if (!res.finalResponseSent) {
      res.send(SipStatus.TemporarilyUnavailable, 'Do Not Disturb', {
        headers: { 'Reason': 'SIP;cause=480;text="Do Not Disturb"' },
      });
    }
  }

  private async forwardCall(req: any, res: any, target: string, callId: string, callingNumber: string): Promise<void> {
    const reg = this.db.getRegistration(target);
    if (!reg) {
      // Forward target not registered → try PSTN mobile fallback
      const targetUser = this.db.getUser(target);
      if (targetUser?.mobile && this.trunk.isEnabled) {
        console.log(`📱 Forward PSTN fallback: ${target} → mobile ${targetUser.mobile}`);
        const ok = await this.trunk.routeCall(this.srf, req, res, targetUser.mobile);
        this.db.updateCall(callId, { status: ok ? CallStatus.Answered : CallStatus.Failed });
        return;
      }
      console.log(`❌ Forward target ${target} not registered`);
      this.notifyFn?.(callingNumber, CallNotifyEvent.Unavailable, { callId });
      this.db.updateCall(callId, { status: CallStatus.Missed });
      if (!res.finalResponseSent) res.send(SipStatus.TemporarilyUnavailable);
      return;
    }

    const contactUriMatch = reg.contact.match(/<([^>]+)>/);
    const contactUri = contactUriMatch ? contactUriMatch[1] : reg.contact;

    console.log(`📞 Forwarding to ${target} (${contactUri})`);
    this.notifyFn?.(callingNumber, CallNotifyEvent.Forwarding, { target, callId });

    const fwdOpts: any = {
      proxyRequestHeaders: ['to', 'from', 'cseq', 'max-forwards', 'content-type'],
      proxyResponseHeaders: ['contact', 'allow', 'supported'],
    };

    try {
      const { uas, uac } = await this.srf.createB2BUA(req, res, contactUri, fwdOpts);

      console.log(`✅ Call forwarded: ${callingNumber} → ${target}`);
      this.notifyFn?.(callingNumber, CallNotifyEvent.Answered, { target, callId });
      // Audit the transfer (also drives the `call.transferred` webhook event).
      this.audit.log('call_forwarded', callingNumber, { to: target, callId });

      const onDestroy = () => {
        this.db.updateCall(callId, { status: CallStatus.Ended, endTime: new Date().toISOString() });
      };
      uas.on('destroy', () => { destroyQuietly(uac); onDestroy(); });
      uac.on('destroy', () => { destroyQuietly(uas); onDestroy(); });

      this.db.updateCall(callId, { status: CallStatus.Answered });
    } catch (fwdErr: any) {
      console.error(`❌ Forward to ${target} failed:`, fwdErr.message);
      this.notifyFn?.(callingNumber, CallNotifyEvent.Failed, { reason: CallNotifyReason.ForwardFailed, callId });
      this.db.updateCall(callId, { status: CallStatus.Failed });
      if (!res.finalResponseSent) res.send(SipStatus.ServiceUnavailable);
    }
  }
}
