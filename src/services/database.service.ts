import { CallLog, SipUser, SipRegistration, Voicemail, DbEvent, config, TtlCache, type BalanceDebitJob, type TranscriptStatus } from '@/core';
import { EventEmitter } from 'events';
import {
  loadAllUsers,
  loadUserByExtension,
  loadAllBlocked,
  loadAllForwarding,
  loadAllPstn,
  loadAllBalances,
  loadBlockedByExtension,
  loadForwardingByExtension,
  loadPstnByExtension,
  loadBalanceByExtension,
  loadRecentCalls,
  insertVoicemail,
  selectVoicemailsWithUnread,
  selectVoicemail,
  updateVoicemailRead,
  removeVoicemail,
  countUnreadVoicemails,
  updateVoicemailTranscript,
  selectPendingTranscripts,
  insertTranscriptLine,
  loadIvrFlowByExtension,
  loadEnabledIvrFlowExtensions,
  loadConnectorById,
  loadRoutingRuleByNumber,
  loadEnabledWebhooks,
  loadAiAgentById,
  loadEnabledAiAgents,
  loadAllContactPhones,
  loadContactPhonesByOwner,
  type ConnectorRecord,
  type RoutingRuleRecord,
  type WebhookRecord,
  type AiAgentRecord,
  type ForwardingRow,
  type PstnRow,
} from './postgres';
import type { IvrFlowGraph } from '@/sip/ivr/flow.types';
import { getRedis } from './redis';
import crypto from 'crypto';

/** Shared-cache TTL for a cached IVR flow graph (backstop; the Go API DELs on edit). */
const IVR_CACHE_TTL_SECONDS = 24 * 60 * 60;
/** In-process flow cache in front of Redis; NOTIFY invalidates it on every save. */
const IVR_MEMORY_TTL_MS = 3 * 60 * 1000;
/** Lookup caches are invalidated by NOTIFY; the TTL and cap only bound memory. */
const LOOKUP_CACHE = { maxEntries: 5000, ttlMs: 10 * 60 * 1000 };

/**
 * Redis key for a flow's cached graph. The entry extension is globally unique
 * (one flow per extension — DB uniqueIndex), so a short SHA-256 hash of it is a
 * unique, fixed-length key that never collides across users (nobody else can own
 * 6000). The Go API derives the SAME key to invalidate on every save/delete.
 */
function ivrCacheKey(extension: string): string {
  return `ivr:${crypto.createHash('sha256').update(extension).digest('hex').slice(0, 16)}`;
}

/**
 * Minimal shape of the rating engine the DatabaseService depends on. Declared
 * structurally (rather than importing RatingService) so the rating service can
 * import call types from here without a circular dependency.
 */
export interface CallRater {
  applyToEndedCall(call: CallLog, updates: Partial<CallLog>, planId?: number | null): Partial<CallLog>;
  /** Cheapest possible charge for a destination under a plan; null if unrateable. */
  estimateMinCharge(dialed: string, planId?: number | null): { cost: number; currency: string } | null;
  /** True when a rate book is loaded but no rate matches the destination. */
  isUnrated(dialed: string, planId?: number | null): boolean;
}

export class DatabaseService extends EventEmitter {
  private users = new Map<string, SipUser>();
  private callLogs: CallLog[] = [];
  private registrations = new Map<string, SipRegistration>();
  /** phone number → extension lookup */
  private phoneIndex = new Map<string, string>();
  /**
   * The set of entry extensions that have an ENABLED IVR flow. Read
   * synchronously on the INVITE path so the dial-plan can route a dialed number
   * into the IVR even though it is not a provisioned SIP user. Refreshed by
   * hydrateFromPostgres (at startup and on every sync re-hydrate).
   */
  private ivrFlowExtensions = new Set<string>();
  private ivrFlows = new TtlCache<string, IvrFlowGraph | null>({ maxEntries: 500, ttlMs: IVR_MEMORY_TTL_MS });
  /**
   * Per-id connector cache (email / webhook integrations the IVR builder
   * triggers). A present value is the loaded row; `null` is a negative cache.
   * Invalidated per-id on a `connectors` NOTIFY and cleared on listener
   * reconnect, exactly like the IVR-flow cache above.
   */
  private connectors = new TtlCache<number, ConnectorRecord | null>(LOOKUP_CACHE);
  /**
   * Per-dialed-number routing-rule cache. A present value is the matching
   * enabled rule; `null` is a negative cache ("no rule for this number") so the
   * common case (most calls have no override) doesn't hit Postgres on every
   * INVITE. Cleared wholesale on a `routing_rules` NOTIFY (a single edit can
   * change a rule's match key) and on listener reconnect.
   */
  private routingRules = new TtlCache<string, RoutingRuleRecord | null>(LOOKUP_CACHE);
  /**
   * Owner-extension → their enabled webhooks. The whole (small) `webhooks` set
   * is loaded once and grouped by owner; `null` means "not loaded yet". Cleared
   * wholesale on a `webhooks` NOTIFY and on listener reconnect, then lazily
   * reloaded on the next lookup. Read by the webhook dispatcher on call events.
   */
  private webhooks: Map<string, WebhookRecord[]> | null = null;
  /**
   * Per-id AI-agent cache. A present value is the loaded enabled agent; `null`
   * is a negative cache ("no enabled agent for this id"). Plus a lazily-built
   * owner→agents index for the offline-DID fallback. Both are cleared wholesale
   * on an `ai_agents` NOTIFY and on listener reconnect (see clearAiAgentCache).
   * Read by the media runtime when a call is routed to an AI agent.
   */
  private aiAgents = new TtlCache<number, AiAgentRecord | null>(LOOKUP_CACHE);
  private aiAgentsByOwner: Map<string, AiAgentRecord[]> | null = null;
  /**
   * Owner-extension → (normalized phone key → contact name). Powers inbound
   * caller-ID enrichment: when an external number rings a user, their saved
   * contact name is shown instead of the raw number. Loaded in bulk at startup
   * and refreshed per-owner on a `contacts` NOTIFY.
   */
  private contactsByPhone = new Map<string, Map<string, string>>();
  /**
   * Optional call rater. Injected (not imported) to avoid a module cycle with
   * the rating service. When set, a call transitioning to `ended` is priced here
   * — the single choke point every terminal `ended` flows through — so cost is
   * stamped before the record is mirrored to Postgres, with no per-handler hooks.
   */
  private rater?: CallRater;

  /** Provide the rating engine used to price calls at end-of-call. */
  setRater(rater: CallRater): void {
    this.rater = rater;
  }

  /**
   * Hydrate the in-memory user store from the shared Postgres database so that
   * users created through the Go API (which the SIP/WS layers don't otherwise
   * know about) can register and be called. Identity fields are refreshed while
   * any live state already in memory (registration, routing rules) is preserved,
   * so this is safe to call again later (e.g. on a sync event). Returns the
   * number of users loaded.
   */
  async hydrateFromPostgres(): Promise<number> {
    const rows = await loadAllUsers();
    for (const row of rows) {
      this.upsertUser({
        extension: row.extension,
        username: row.username,
        name: row.name,
        mobile: row.mobile,
      });
    }
    await this.hydrateAllDetail();
    await this.hydrateIvrFlowExtensions();
    await this.hydrateAllContacts();
    return rows.length;
  }

  /**
   * Hydrate the in-memory call log from the shared Postgres call_records table
   * so "recents" survive a restart. The in-memory log is what the HTTP API
   * serves, but it starts empty on each boot — without this, history would be
   * blank after a reboot even though the rows persist in Postgres. Replace-only:
   * it overwrites whatever is in memory (called once at startup, before any new
   * calls are logged). Returns the number of calls loaded.
   */
  async hydrateCallsFromPostgres(limit = 500): Promise<number> {
    const calls = await loadRecentCalls(limit);
    this.callLogs = calls;
    return calls.length;
  }

  /**
   * Bulk-load every user's contacts that carry a phone number and index them by
   * owner for inbound caller-ID enrichment. Fully replaces the prior index.
   */
  async hydrateAllContacts(): Promise<void> {
    const rows = await loadAllContactPhones();
    const next = new Map<string, Map<string, string>>();
    for (const r of rows) {
      let byPhone = next.get(r.owner_extension);
      if (!byPhone) { byPhone = new Map(); next.set(r.owner_extension, byPhone); }
      for (const key of DatabaseService.phoneKeys(r.phone)) byPhone.set(key, r.name);
    }
    this.contactsByPhone = next;
  }

  /** Refresh one owner's contact→name index (triggered on a `contacts` NOTIFY). */
  async hydrateContactsByOwner(owner: string): Promise<void> {
    const rows = await loadContactPhonesByOwner(owner);
    if (rows.length === 0) { this.contactsByPhone.delete(owner); return; }
    const byPhone = new Map<string, string>();
    for (const r of rows) {
      for (const key of DatabaseService.phoneKeys(r.phone)) byPhone.set(key, r.name);
    }
    this.contactsByPhone.set(owner, byPhone);
  }

  /**
   * The name `ownerExt` has saved for `phone` in their personal contacts, or
   * undefined. Matches on full digits and on the last 10 digits so a stored
   * +91… number still matches a local-format inbound number and vice-versa.
   */
  lookupContactName(ownerExt: string, phone: string): string | undefined {
    const byPhone = this.contactsByPhone.get(ownerExt);
    if (!byPhone || !phone) return undefined;
    for (const key of DatabaseService.phoneKeys(phone)) {
      const name = byPhone.get(key);
      if (name) return name;
    }
    return undefined;
  }

  /** Candidate match keys for a phone: digits-only, plus its last 10 digits. */
  private static phoneKeys(phone: string): string[] {
    const digits = (phone || '').replace(/\D/g, '');
    if (!digits) return [];
    return digits.length > 10 ? [digits, digits.slice(-10)] : [digits];
  }

  /**
   * Bulk-load every user's blocking / forwarding / PSTN detail from Postgres in
   * three queries and apply it to the in-memory users. Done once at startup so
   * routing works even for users who never register (forward-on-unavailable,
   * inbound PSTN to an offline user). Each call fully replaces the prior detail.
   */
  private async hydrateAllDetail(): Promise<void> {
    const [blocked, forwarding, pstn] = await Promise.all([
      loadAllBlocked(),
      loadAllForwarding(),
      loadAllPstn(),
    ]);

    // Reset routing detail on all users first so removed rows don't linger.
    for (const user of this.getUsers()) {
      user.blockedNumbers = [];
      user.forwardOnBusy = undefined;
      user.forwardOnNoAnswer = undefined;
      user.forwardOnUnavailable = undefined;
      user.pstnForwardToBrowser = false;
      user.pstnForwardTarget = undefined;
      user.dnd = false;
      user.ratePlanId = undefined;
      user.outboundCallerId = undefined;
      user.balance = undefined;
      user.balanceCurrency = undefined;
      user.recordingEnabled = false;
      this.applyNotify(user, null);
    }

    for (const b of blocked) {
      const user = this.users.get(b.extension);
      if (user) (user.blockedNumbers ??= []).push(b.number);
    }
    for (const f of forwarding) {
      this.applyForwardingRow(this.users.get(f.extension), f);
    }
    for (const p of pstn) {
      this.applyPstn(this.users.get(p.extension), p.pstn_enabled, p.pstn_mobile, p.dnd, p.rate_plan_id, p.outbound_caller_id, p.recording_enabled);
      this.applyNotify(this.users.get(p.extension), p);
    }
    // Prepaid wallets are only hydrated when billing is on, so a workspace with
    // prepaid off never pays for the extra query.
    if (config.billing.prepaidEnabled) {
      const balances = await loadAllBalances();
      for (const bal of balances) {
        this.applyBalance(this.users.get(bal.extension), bal.balance, bal.currency);
      }
    }
  }

  /**
   * Refresh a single user's blocking / forwarding / PSTN detail from Postgres.
   * Triggered on SIP REGISTER to pick up dashboard changes made while running.
   * No-op if the user isn't in memory. Fully replaces that user's detail.
   */
  async hydrateUserDetail(extension: string): Promise<void> {
    const user = this.users.get(extension);
    if (!user) return;

    const [blocked, forwarding, pstn] = await Promise.all([
      loadBlockedByExtension(extension),
      loadForwardingByExtension(extension),
      loadPstnByExtension(extension),
    ]);

    user.blockedNumbers = blocked.map((b) => b.number);
    user.forwardOnBusy = undefined;
    user.forwardOnNoAnswer = undefined;
    user.forwardOnUnavailable = undefined;
    for (const f of forwarding) this.applyForwardingRow(user, f);
    this.applyPstn(user, pstn?.pstn_enabled ?? false, pstn?.pstn_mobile ?? null, pstn?.dnd ?? false, pstn?.rate_plan_id ?? null, pstn?.outbound_caller_id ?? null, pstn?.recording_enabled ?? false);
    this.applyNotify(user, pstn);
    if (config.billing.prepaidEnabled) {
      const bal = await loadBalanceByExtension(extension);
      this.applyBalance(user, bal?.balance ?? null, bal?.currency ?? null);
    } else {
      user.balance = undefined;
      user.balanceCurrency = undefined;
    }
  }

  /** Map a forwarding_rules row onto the matching SipUser field. */
  private applyForwardingRow(user: SipUser | undefined, row: ForwardingRow): void {
    if (!user) return;
    const target = row.target || undefined;
    switch (row.type) {
      case 'busy': user.forwardOnBusy = target; break;
      case 'noAnswer': user.forwardOnNoAnswer = target; break;
      case 'unavailable': user.forwardOnUnavailable = target; break;
    }
  }

  /** Map user_settings notification-preference columns onto the SipUser. A null
   * row (no settings) applies the DB defaults (push on, missed-email off). */
  private applyNotify(user: SipUser | undefined, row: PstnRow | null | undefined): void {
    if (!user) return;
    user.notifyMissedPush = row?.notify_missed_push ?? true;
    user.notifyMissedEmail = row?.notify_missed_email ?? false;
    user.notifyVoicemailPush = row?.notify_vm_push ?? true;
    user.notifyVoicemailEmail = row?.notify_vm_email ?? true;
    user.notificationEmail = row?.notification_email || undefined;
  }

  /** Map user_settings PSTN + DND + billing fields onto the SipUser. */
  private applyPstn(
    user: SipUser | undefined,
    enabled: boolean,
    mobile: string | null,
    dnd = false,
    ratePlanId: number | null = null,
    outboundCallerId: string | null = null,
    recordingEnabled = false,
  ): void {
    if (!user) return;
    user.pstnForwardToBrowser = enabled;
    user.pstnForwardTarget = mobile || undefined;
    user.dnd = dnd;
    user.ratePlanId = ratePlanId ?? undefined;
    user.outboundCallerId = outboundCallerId ?? undefined;
    user.recordingEnabled = recordingEnabled;
  }

  /** Map a user_balances row onto the SipUser wallet fields (0 stays 0). */
  private applyBalance(user: SipUser | undefined, balance: number | null, currency: string | null): void {
    if (!user) return;
    user.balance = balance ?? undefined;
    user.balanceCurrency = currency || undefined;
  }

  /**
   * Insert or update a user's identity in the in-memory maps, preserving any
   * live/routing state on an existing entry. Keeps the extension and username
   * lookups and the phone-number index in sync. Passwords are not stored — Node
   * no longer authenticates with them.
   */
  private upsertUser(identity: { extension: string; username: string; name: string; mobile: string }): void {
    const existing = this.users.get(identity.extension);
    const user: SipUser = existing
      ? { ...existing, ...identity }
      : { ...identity, registered: false };
    this.users.set(user.extension, user);
    this.users.set(user.username, user);
    if (user.mobile) {
      this.phoneIndex.set(user.mobile.replace(/\D/g, ''), user.extension);
    }
  }

  /**
   * Reconcile a single user with Postgres after a change notification. Loads the
   * row by extension: if it exists the identity + routing detail are refreshed;
   * if it's gone (deleted) the user is removed from memory. This one method
   * therefore handles INSERT, UPDATE and DELETE uniformly — the caller only has
   * to know which extension changed.
   */
  async syncUser(extension: string): Promise<void> {
    const row = await loadUserByExtension(extension);
    if (!row) {
      this.removeUser(extension);
      return;
    }
    this.upsertUser({
      extension: row.extension,
      username: row.username,
      name: row.name,
      mobile: row.mobile,
    });
    await this.hydrateUserDetail(row.extension);
  }

  /**
   * Remove a user from the in-memory store and drop any live SIP registration.
   * Clears every index that points at them (extension, username, phone number).
   */
  removeUser(extension: string): void {
    const user = this.users.get(extension);
    if (!user) return;
    this.users.delete(user.extension);
    this.users.delete(user.username);
    if (user.mobile) this.phoneIndex.delete(user.mobile.replace(/\D/g, ''));
    this.registrations.delete(user.extension);
  }

  /** Lookup extension by phone number */
  getExtensionByPhone(phone: string): string | undefined {
    const digits = phone.replace(/\D/g, '');
    // Mobiles are stored as +91XXXXXXXXXX; a bare 10-digit Indian number still matches.
    return this.phoneIndex.get(digits) ?? (/^[6-9]\d{9}$/.test(digits) ? this.phoneIndex.get('91' + digits) : undefined);
  }

  /** Lookup user by phone number */
  getUserByPhone(phone: string): SipUser | undefined {
    const ext = this.getExtensionByPhone(phone);
    return ext ? this.users.get(ext) : undefined;
  }

  // ─── Users ───────────────────────────────────────────

  getUser(extensionOrUsername: string): SipUser | undefined {
    return this.users.get(extensionOrUsername);
  }

  /**
   * Cheapest possible charge for dialing `dialed` under the plan assigned to
   * `ext`, used by the prepaid pre-call gate. Returns null when the call is
   * unrateable (no rater, no plan, or no matching prefix) — such calls are never
   * balance-blocked. Reads entirely from memory (no DB on the call path).
   */
  estimateMinCharge(dialed: string, ext?: string): { cost: number; currency: string } | null {
    if (!this.rater) return null;
    const user = ext ? this.users.get(ext) : undefined;
    return this.rater.estimateMinCharge(dialed, user?.ratePlanId ?? null);
  }

  /**
   * Whether dialing `dialed` is UNRATED under `ext`'s plan (a rate book exists
   * but no prefix matches). Drives the optional block-unrated toll-fraud gate.
   * Returns false when there's no rater or no rate book loaded, so a workspace
   * without rates configured is never gated. Reads entirely from memory.
   */
  isUnratedDestination(dialed: string, ext?: string): boolean {
    if (!this.rater) return false;
    const user = ext ? this.users.get(ext) : undefined;
    return this.rater.isUnrated(dialed, user?.ratePlanId ?? null);
  }

  addUser(user: SipUser): void {
    this.users.set(user.extension, user);
    this.users.set(user.username, user);
  }

  getUsers(): SipUser[] {
    const seen = new Set<string>();
    const result: SipUser[] = [];
    for (const [, user] of this.users) {
      if (!seen.has(user.extension)) {
        seen.add(user.extension);
        result.push(user);
      }
    }
    return result;
  }

  // ─── Registrations ───────────────────────────────────

  registerUser(extension: string, contact: string, expires: number, ua?: string, source?: { address: string; port: number; protocol: string }): void {
    this.registrations.set(extension, { contact, expires, ua, source });
    const user = this.users.get(extension);
    if (user) {
      user.registered = true;
      user.contact = contact;
      user.userAgent = ua;
    }
  }

  unregisterUser(extension: string): void {
    this.registrations.delete(extension);
    const user = this.users.get(extension);
    if (user) {
      user.registered = false;
      user.contact = undefined;
    }
  }

  getRegistration(extension: string): SipRegistration | undefined {
    return this.registrations.get(extension);
  }

  isRegistered(extension: string): boolean {
    return this.registrations.has(extension);
  }

  // ─── Call Logs ───────────────────────────────────────

  logCall(data: CallLog): void {
    // Resolve each leg to the local extension that owns it (best-effort) so call
    // history can be looked up by user with an exact match — including PSTN legs,
    // where from/to hold an external number, not the extension. Undefined when a
    // leg is external / not a local user.
    data.fromExt = this.resolveExtension(data.from);
    data.toExt = this.resolveExtension(data.to);
    this.callLogs.unshift(data);
    if (this.callLogs.length > 500) this.callLogs.pop();
    // Mirror to the shared Postgres call_records table via the write queue.
    this.emit(DbEvent.CallUpserted, data);
  }

  /**
   * Resolve a call leg (an extension, username, or phone number) to the local
   * user's extension, or undefined if it doesn't belong to a known user. Tries a
   * direct extension/username hit first, then a phone-number match.
   */
  private resolveExtension(leg: string): string | undefined {
    if (!leg) return undefined;
    const direct = this.users.get(leg);
    if (direct) return direct.extension;
    return this.getUserByPhone(leg)?.extension;
  }

  /** The most recent in-memory call record with this id, or undefined. Used by
   * the webhook dispatcher to enrich audit-derived events with a full call. */
  getCall(callId: string): CallLog | undefined {
    return this.callLogs.find(c => c.id === callId);
  }

  updateCall(callId: string, updates: Partial<CallLog>): void {
    const call = this.callLogs.find(c => c.id === callId);
    if (call) {
      const prevStatus = call.status;
      // Price billable calls exactly once, as they reach the terminal `ended`
      // state (the only status that carries final talk time). The rater merges
      // cost/currency/ratePrefix/billedSecs into the updates before they're
      // applied and mirrored to Postgres; non-billable calls pass through.
      let next = updates;
      if (this.rater && updates.status === 'ended' && call.cost === undefined) {
        // Price with the calling user's assigned plan (falls back to the default
        // plan inside the rater when undefined). The caller is the local leg on
        // an outbound call — resolve their extension to read ratePlanId.
        const caller = call.fromExt ? this.users.get(call.fromExt) : this.getUserByPhone(call.from);
        next = this.rater.applyToEndedCall(call, updates, caller?.ratePlanId ?? null);
        // Prepaid: queue a wallet debit for the rated cost, keyed on the call id
        // so it applies at most once even across queue retries or a repeated
        // `ended`. Only the resolved local caller is charged; unrated/zero-cost
        // calls emit nothing. The debit is written to Postgres by the queue.
        if (
          config.billing.prepaidEnabled &&
          caller &&
          typeof next.cost === 'number' &&
          next.cost > 0
        ) {
          this.emit(DbEvent.BalanceDebit, {
            extension: caller.extension,
            callId: call.id,
            amount: next.cost,
            currency: next.currency ?? config.billing.currency,
          } satisfies BalanceDebitJob);
        }
      }
      Object.assign(call, next);
      this.emit(DbEvent.CallUpserted, call);
      // Notify the callee once, on the transition INTO a missed state (covers
      // busy/no-answer/offline/DND paths uniformly). Voicemail has its own event.
      if (next.status === 'missed' && prevStatus !== 'missed') {
        this.emit(DbEvent.CallMissed, call);
      }
    }
  }

  // ─── Block List ──────────────────────────────────────

  blockNumber(extension: string, numberToBlock: string): boolean {
    const user = this.users.get(extension);
    if (!user) return false;
    if (!user.blockedNumbers) user.blockedNumbers = [];
    if (!user.blockedNumbers.includes(numberToBlock)) {
      user.blockedNumbers.push(numberToBlock);
    }
    return true;
  }

  unblockNumber(extension: string, number: string): boolean {
    const user = this.users.get(extension);
    if (!user || !user.blockedNumbers) return false;
    user.blockedNumbers = user.blockedNumbers.filter(n => n !== number);
    return true;
  }

  isBlocked(calleeExtension: string, callerNumber: string): boolean {
    const user = this.users.get(calleeExtension);
    return user?.blockedNumbers?.includes(callerNumber) ?? false;
  }

  getBlockedNumbers(extension: string): string[] {
    return this.users.get(extension)?.blockedNumbers || [];
  }

  // ─── Call Forwarding ─────────────────────────────────

  setForwarding(extension: string, type: 'busy' | 'noAnswer' | 'unavailable', target: string | null): boolean {
    const user = this.users.get(extension);
    if (!user) return false;
    switch (type) {
      case 'busy': user.forwardOnBusy = target || undefined; break;
      case 'noAnswer': user.forwardOnNoAnswer = target || undefined; break;
      case 'unavailable': user.forwardOnUnavailable = target || undefined; break;
    }
    return true;
  }

  getForwarding(extension: string): { busy?: string; noAnswer?: string; unavailable?: string } {
    const user = this.users.get(extension);
    return {
      busy: user?.forwardOnBusy,
      noAnswer: user?.forwardOnNoAnswer,
      unavailable: user?.forwardOnUnavailable,
    };
  }

  setPstnForward(extension: string, enabled: boolean, target?: string): boolean {
    const user = this.users.get(extension);
    if (!user) return false;
    user.pstnForwardToBrowser = enabled;
    user.pstnForwardTarget = target || undefined;
    return true;
  }

  getPstnForward(extension: string): { enabled: boolean; target?: string } {
    const user = this.users.get(extension);
    return { enabled: user?.pstnForwardToBrowser ?? false, target: user?.pstnForwardTarget };
  }

  /** Find a user who has pstnForwardToBrowser enabled and matches the given phone number */
  findPstnForwardTarget(calledNumber: string): { user: SipUser; target: string } | undefined {
    const normalized = calledNumber.replace(/[^0-9]/g, '').slice(-10);
    for (const [, user] of this.users) {
      if (!user.pstnForwardToBrowser || !user.mobile) continue;
      const userMobile = user.mobile.replace(/[^0-9]/g, '').slice(-10);
      if (userMobile === normalized) {
        // target is either configured target or user's own extension
        const target = user.pstnForwardTarget || user.extension;
        return { user, target };
      }
    }
    return undefined;
  }

  // ─── Voicemail ───────────────────────────────────────
  // Voicemails live only in the shared Postgres `voicemails` table (no in-memory
  // copy): the IVR inserts on record, the HTTP API reads/updates/deletes on
  // demand. So messages are durable across restarts and shared with the Go
  // dashboard without any sync. These delegate straight to the repo.

  /** Resolves to the new row id. */
  async addVoicemail(vm: Voicemail): Promise<string> {
    const id = await insertVoicemail(vm);
    this.emit(DbEvent.VoicemailSaved, vm);
    return id;
  }

  setVoicemailTranscript(id: string, status: TranscriptStatus, transcript?: string): Promise<void> {
    return updateVoicemailTranscript(id, status, transcript);
  }

  pendingTranscripts(): Promise<Voicemail[]> {
    return selectPendingTranscripts();
  }

  /** Persist one live-call utterance; best-effort (logged, never thrown). */
  async addTranscriptLine(callId: string, speaker: string, text: string): Promise<void> {
    try {
      await insertTranscriptLine(callId, speaker, text);
    } catch (err: any) {
      console.warn(`⚠️ Transcript insert failed [${callId}]: ${err?.message}`);
    }
  }

  /** A mailbox's voicemails (newest first) plus its unread count, in one query. */
  getVoicemailsWithUnread(mailbox: string): Promise<{ voicemails: Voicemail[]; unread: number }> {
    return selectVoicemailsWithUnread(mailbox);
  }

  getVoicemail(mailbox: string, id: string): Promise<Voicemail | undefined> {
    return selectVoicemail(mailbox, id);
  }

  markVoicemailRead(mailbox: string, id: string): Promise<boolean> {
    return updateVoicemailRead(mailbox, id);
  }

  /** Delete a voicemail; resolves to the deleted row's filename (for cleanup) or undefined. */
  deleteVoicemail(mailbox: string, id: string): Promise<string | undefined> {
    return removeVoicemail(mailbox, id);
  }

  unreadVoicemailCount(mailbox: string): Promise<number> {
    return countUnreadVoicemails(mailbox);
  }

  // ─── IVR flows ───────────────────────────────────────
  // Visual IVR flows are authored in the dashboard and persisted by the Go API
  // in the shared `ivr_flows` table. The SIP runtime only READS them, keyed by
  // the dialed DID/extension, through a shared Redis cache the Go API DELs on
  // every save/delete — so a builder edit (e.g. new prompt text) is picked up on
  // the next call with no restart and no dependency on LISTEN/NOTIFY.

  /**
   * The enabled IVR flow for a dialed DID/extension, or undefined when none
   * exists. A short in-process cache sits in front of the shared Redis cache
   * (key = short hash of the extension; an empty string is a negative cache).
   * On a miss (or Redis down) it loads from Postgres and refills both. A DB
   * error returns undefined (the caller falls back to the built-in menu) and is
   * NOT cached.
   */
  async getIvrFlow(extension: string): Promise<IvrFlowGraph | undefined> {
    const local = this.ivrFlows.lookup(extension);
    if (local.hit) return local.value ?? undefined;
    try {
      const flow = await this.loadIvrFlow(extension);
      this.ivrFlows.set(extension, flow ?? null);
      return flow;
    } catch (err: any) {
      console.warn(`⚠️ IVR: flow lookup failed for ${extension}: ${err?.message}`);
      return undefined;
    }
  }

  /** Redis, then Postgres. Throws on a DB error so the caller can skip caching it. */
  private async loadIvrFlow(extension: string): Promise<IvrFlowGraph | undefined> {
    const key = ivrCacheKey(extension);
    try {
      const redis = await getRedis();
      const cached = await redis.get(key);
      if (cached !== null) {
        if (cached === '') return undefined; // negative cache: no enabled flow
        try { return JSON.parse(cached) as IvrFlowGraph; } catch { /* corrupt → reload below */ }
      }
    } catch (err: any) {
      console.warn(`⚠️ IVR: Redis read failed for ${extension}: ${err?.message}`);
    }
    const flow = await loadIvrFlowByExtension(extension);
    try {
      const redis = await getRedis();
      await redis.set(key, flow ? JSON.stringify(flow) : '', { EX: IVR_CACHE_TTL_SECONDS });
    } catch { /* best-effort cache fill */ }
    return flow;
  }

  /** Best-effort DEL of a flow's shared Redis cache entry. */
  private async delIvrCache(extension: string): Promise<void> {
    try {
      const redis = await getRedis();
      await redis.del(ivrCacheKey(extension));
    } catch (err: any) {
      console.warn(`⚠️ IVR: Redis del failed for ${extension}: ${err?.message}`);
    }
  }

  /** Drop one extension's cached flow (on an `ivr_flows` change NOTIFY). */
  invalidateIvrFlow(extension: string): void {
    void this.delIvrCache(extension);
  }

  /**
   * Apply a single `ivr_flows` change (the `ivr_flows_changed` NOTIFY payload is
   * the affected extension). Drops that flow's cached graph AND re-evaluates
   * whether the extension still has an ENABLED flow — an incremental "fetch the
   * one row and merge", never a full reload. So builder edits (create / enable /
   * disable / delete) apply live with no restart and no rescanning every flow.
   */
  async syncIvrFlowExtension(extension: string): Promise<void> {
    // Belt-and-suspenders: the Go API already DELs the shared Redis key on every
    // save/delete, but drop it here too so a direct-SQL edit still invalidates.
    this.ivrFlows.delete(extension);
    await this.delIvrCache(extension);
    try {
      const flow = await loadIvrFlowByExtension(extension);
      if (flow) this.ivrFlowExtensions.add(extension);
      else this.ivrFlowExtensions.delete(extension);
      console.log(
        `🔄 IVR: flow ${extension} changed → Redis cache dropped, ` +
          `${flow ? 'enabled (latest nodes/text reload on next call)' : 'disabled/removed'} ` +
          `(${this.ivrFlowExtensions.size} enabled flow extension(s))`,
      );
    } catch (err: any) {
      console.warn(`⚠️ IVR: flow-extension sync failed for ${extension}: ${err?.message}`);
    }
  }

  /**
   * No-op for the graph cache: it now lives in shared Redis and the Go API DELs
   * each key on write, so there is nothing to clear on a listener reconnect (the
   * routing Set is re-hydrated separately). Kept for the sync wiring.
   */
  clearIvrFlowCache(): void {
    this.ivrFlows.clear();
  }

  /**
   * True when the dialed number is the entry extension of an enabled IVR flow.
   * Used by the INVITE path to route a flow extension (e.g. an auto-attendant on
   * 6002) into the IVR instead of rejecting it as an unknown internal extension.
   */
  isIvrFlowExtension(extension: string): boolean {
    return this.ivrFlowExtensions.has(extension);
  }

  /**
   * Reload the set of enabled IVR-flow entry extensions from Postgres. Replaces
   * the set wholesale; best-effort (a DB error leaves the previous set intact so
   * a transient blip can't silently break IVR routing). Called at startup and on
   * a sync-listener reconnect (to catch any changes missed while disconnected).
   */
  async hydrateIvrFlowExtensions(): Promise<void> {
    try {
      const exts = await loadEnabledIvrFlowExtensions();
      this.ivrFlowExtensions = new Set(exts);
    } catch (err: any) {
      console.warn(`⚠️ IVR: flow-extension hydrate failed: ${err?.message}`);
    }
  }

  // ─── Routing rules ───────────────────────────────────
  // Per-user inbound routing rules are authored in the dashboard and persisted
  // by the Go API in the shared `routing_rules` table. The SIP runtime only
  // READS them, keyed by the dialed number, with a small in-memory cache kept
  // fresh by the routing-rule-sync LISTEN/NOTIFY listener (see
  // clearRoutingRuleCache).

  /**
   * The enabled routing rule overriding a dialed number, or undefined when none
   * exists. Caches both hits and misses; a DB error returns undefined (the
   * caller falls back to default routing) and is NOT cached.
   */
  async getRoutingRule(number: string): Promise<RoutingRuleRecord | undefined> {
    const cached = this.routingRules.lookup(number);
    if (cached.hit) return cached.value ?? undefined;
    try {
      const rule = await loadRoutingRuleByNumber(number);
      this.routingRules.set(number, rule ?? null);
      return rule;
    } catch (err: any) {
      console.warn(`⚠️ Routing: rule lookup failed for ${number}: ${err?.message}`);
      return undefined;
    }
  }

  /** Drop all cached routing rules (on a `routing_rules` change or reconnect). */
  clearRoutingRuleCache(): void {
    this.routingRules.clear();
  }

  // ─── Webhooks ────────────────────────────────────────
  // Per-user outbound call-event webhooks authored in the dashboard and
  // persisted by the Go API in the shared `webhooks` table. The SIP runtime only
  // READS them, grouped by owner extension, with the whole (small) enabled set
  // cached in memory and kept fresh by the webhook-sync LISTEN/NOTIFY listener
  // (see clearWebhookCache). The dispatcher reads them on call events.

  /**
   * Every enabled webhook owned by `owner`, or [] when they have none. Lazily
   * loads and groups the whole enabled set on first use; a DB error returns []
   * (no deliveries) and is NOT cached, so the next call retries.
   */
  async getWebhooksForOwner(owner: string): Promise<WebhookRecord[]> {
    if (!owner) return [];
    if (this.webhooks === null) {
      try {
        const all = await loadEnabledWebhooks();
        const byOwner = new Map<string, WebhookRecord[]>();
        for (const hook of all) {
          const list = byOwner.get(hook.ownerExtension);
          if (list) list.push(hook);
          else byOwner.set(hook.ownerExtension, [hook]);
        }
        this.webhooks = byOwner;
      } catch (err: any) {
        console.warn(`⚠️ Webhooks: load failed: ${err?.message}`);
        return [];
      }
    }
    return this.webhooks.get(owner) ?? [];
  }

  /** Drop the cached webhook set (on a `webhooks` change or reconnect). */
  clearWebhookCache(): void {
    this.webhooks = null;
  }

  // ─── AI agents ───────────────────────────────────────
  // Per-user AI voice agents authored in the dashboard and persisted by the Go
  // API in the shared `ai_agents` table. The media runtime only READS them — by
  // id when a call is routed to a specific agent (routing rule / IVR node), or by
  // owner for the offline-DID fallback. Kept fresh by the ai-agent-sync LISTEN/
  // NOTIFY listener (see clearAiAgentCache). Provider keys are NOT here.

  /**
   * The enabled AI agent with this id, or undefined when none exists / it's
   * disabled. Caches both hits and misses; a DB error returns undefined (the
   * caller falls back) and is NOT cached, so the next lookup retries.
   */
  async getAiAgent(id: number): Promise<AiAgentRecord | undefined> {
    if (!Number.isFinite(id) || id <= 0) return undefined;
    const cached = this.aiAgents.lookup(id);
    if (cached.hit) return cached.value ?? undefined;
    try {
      const agent = await loadAiAgentById(id);
      this.aiAgents.set(id, agent ?? null);
      return agent;
    } catch (err: any) {
      console.warn(`⚠️ AiAgent: lookup failed for ${id}: ${err?.message}`);
      return undefined;
    }
  }

  /**
   * The owner's default AI agent (their most-recently-created enabled one) for
   * the offline-DID fallback, or undefined when they have none. Lazily loads and
   * groups the whole enabled set on first use; a DB error returns undefined and
   * is NOT cached.
   */
  async getDefaultAiAgentForOwner(owner: string): Promise<AiAgentRecord | undefined> {
    if (!owner) return undefined;
    if (this.aiAgentsByOwner === null) {
      try {
        const all = await loadEnabledAiAgents();
        const byOwner = new Map<string, AiAgentRecord[]>();
        for (const agent of all) {
          const list = byOwner.get(agent.ownerExtension);
          if (list) list.push(agent);
          else byOwner.set(agent.ownerExtension, [agent]);
        }
        this.aiAgentsByOwner = byOwner;
      } catch (err: any) {
        console.warn(`⚠️ AiAgent: owner load failed: ${err?.message}`);
        return undefined;
      }
    }
    return this.aiAgentsByOwner.get(owner)?.[0];
  }

  /** Drop all cached AI agents (on an `ai_agents` change or reconnect). */
  clearAiAgentCache(): void {
    this.aiAgents.clear();
    this.aiAgentsByOwner = null;
  }

  // ─── Connectors ──────────────────────────────────────
  // Reusable email/webhook integrations authored in the dashboard and persisted
  // by the Go API in the shared `connectors` table. The SIP runtime only READS
  // them (to send an email / call a webhook from an IVR flow), keyed by id, with
  // a small in-memory cache kept fresh by the connector-sync LISTEN/NOTIFY
  // listener (see invalidateConnector / clearConnectorCache).

  /**
   * The connector with this id, or undefined when none exists. Caches both hits
   * and misses; a DB error returns undefined (the caller skips the action) and
   * is NOT cached.
   */
  async getConnector(id: number): Promise<ConnectorRecord | undefined> {
    const cached = this.connectors.lookup(id);
    if (cached.hit) return cached.value ?? undefined;
    try {
      const connector = await loadConnectorById(id);
      this.connectors.set(id, connector ?? null);
      return connector;
    } catch (err: any) {
      console.warn(`⚠️ Connector: lookup failed for ${id}: ${err?.message}`);
      return undefined;
    }
  }

  /** Drop one connector's cache entry (on a `connectors` change NOTIFY). */
  invalidateConnector(id: number): void {
    this.connectors.delete(id);
  }

  /** Drop all cached connectors (on listener reconnect, to catch missed changes). */
  clearConnectorCache(): void {
    this.connectors.clear();
  }
}
