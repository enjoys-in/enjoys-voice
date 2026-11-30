# Enjoys Voice - Roadmap & TODO

> **Status legend:** ✅ done · 🟡 partial · (unmarked) = not started.
> See [LEARNING.md](LEARNING.md) for a concept-to-code guide of what already exists.

## Audit Log Service — ✅ DONE
- [x] `src/services/audit.service.ts` (env-gated `AUDIT_LOG`, 30s batch flush)
- [x] Logs register/call lifecycle + `call_blocked` events
- [x] Each entry: `{ id, timestamp, extension, event, detail }`
- [x] Persists to Postgres (`audit_logs`, additive to Go's GORM model); Go owns reads (`/api/g/audit`)
- [x] Real-time audit feed in the WebSocket admin panel

## SIP URI Domain — ✅ DONE
- [x] Replace `.invalid` contact domain with `config.server.domain` (e.g., `enjoys.in`)
      — SIP realm now from `SIP_DOMAIN` (falls back to `DOMAIN`) on both Go
      (`config.go`) and Node (`core/config.ts`). The WebRTC Contact still uses the
      RFC 7118 `.invalid` host, which drachtio maps to the live WS connection.
- [x] Client SIP.js URI: `sip:{extension}@{DOMAIN}` read from env `SIP_DOMAIN`
      (`useSipPhone.register` → `UserAgent.makeURI(`sip:${extension}@${domain}`)`,
      domain delivered in `sipConfig.domain` from `/auth/me`)
- [x] Server side: accept registrations for the configured domain (realm = `config.server.domain`)
- [x] From/To headers use `sip:1001@{domain}` format (outbound target host =
      `ua.configuration.uri.host`)

## Caller Name Display (show name, not number) — ✅ DONE
> We ALREADY save `name` at signup: `{ extension, username(=phone), password, name, mobile, registered }`.
> Inbound already shows names (`fromName` via WS, `remoteIdentity.displayName` via SIP).
> Gap is outbound + SIP-level display name. Tasks:
- [x] Outbound: resolve callee name before dialing via **WebSocket** (add a `lookup`/`get_user` WS message → server replies with `{ extension, name, mobile }`; do NOT use REST `/api/lookup`) and pass it as `makeCall(target, targetName)` so `peerName` shows the name
      (`AppShell` resolves explicit name → local contact → WS `lookup` before `makeCall`)
- [x] Set SIP `From` display name on outbound INVITE (UserAgent `displayName` / Inviter `fromDisplayName`) so the callee sees OUR name, not extension
      (`useSipPhone.register` sets `UserAgent.displayName` = our name)
- [x] Set `displayName` to the user's saved `name` (currently set to `extension` in `useSipPhone.register`)
      (`AppShell` passes `settings.displayName ?? user.name ?? extension`)
- [x] Server: stamp `fromName` from `db.getUser(ext)?.name` on all call signaling events (partially done for `incoming_call`)
      (INVITE log, WS `call_event`, and voicemail/IVR paths now fall back to the saved DB name)
- [x] Fallback chain for display: saved contact name → user `name` → mobile/extension number
      (`makeCall`: `targetName || contact.name || target`; voicemail: `callingName || db name || number`)
- [x] (Optional) Local contacts/address book so users can name unknown numbers
      (`contactStore.findContact` provides per-user contact names)

## User Signup via Mobile
> Endpoint exists as `POST /api/g/auth/signup` (`{ name, mobile, password }`).
> OTP/passwordless login still needs an SMS gateway (below).
- [x] Signup endpoint — `POST /api/g/auth/signup` (name + mobile + password;
      mobile is normalized and dup-checked)
- [x] Generate extension automatically — last 7 digits of the mobile, now
      **collision-free** (`uniqueExtension` probes for a free extension since the
      extension doubles as the unique username)
- [x] OTP verification via SMS gateway (Twilio/MSG91/custom)
      — Go `OTPService` + Twilio client; `POST /api/g/auth/otp/request` (purpose
      `signup`|`login`) and `POST /api/g/auth/signup/verify`. `OTP_DEV_ECHO`
      returns the code in non-prod for testing.
- [x] On signup: create SIP user, assign extension, store in DB (user +
      default `user_settings`; Node hydrates it live via LISTEN/NOTIFY)
- [x] Login via mobile + OTP (no password needed for end users)
      — `POST /api/g/auth/login/otp` (mobile + code); web client `goApi.loginOtp`

## Call Routing: SIP → PSTN Fallback — ✅ DONE
- [x] On INVITE: check if callee is registered (SIP-to-SIP)
- [x] If offline/unreachable: `SipServer.routeUnreachable()` chain — PSTN-forward to mobile → forwarding rules → voicemail → spoken "unavailable" → 480
- [x] Per-user PSTN forward (`pstnForwardToBrowser` / `mobile` / `pstnForwardTarget`)
- [x] Stale registration returns `410 Gone`; busy `486`, no-answer `408`/timeout mapped to forwarding branches

## Dial Plan — ✅ DONE
> Implemented in `src/services/dialplan.service.ts` (`resolve()` → `RouteType`)
> with per-type handlers in `src/sip/routes/` (internal/external/ivr/emergency).
- [x] Internal: 7-digit extensions (1001-9999) (`INTERNAL_PATTERN` `\d{4,7}` → `InternalHandler`)
- [x] External: `+{countryCode}{number}` → route via trunk (`normalizeExternal` → `ExternalHandler`)
- [x] IVR: 5000, 1800*, 800* → IVR system (`IVR_PATTERN` incl. toll-free → `IvrHandler`)
- [x] Emergency: configurable per-region (`config.dialplan.emergencyNumbers` via
      `EMERGENCY_NUMBERS` env → `EmergencyHandler` routes straight to the trunk)

## Production Concerns
- [x] Registration store → Redis/Valkey (adapter exists; falls back to in-memory when `REDIS_URL` unset)
- [x] Audit store → PostgreSQL (`audit_logs`, batch-flushed)
- [x] Live data sync → Postgres LISTEN/NOTIFY (Node mirrors Go-owned tables, no polling)
- [x] WSS for SIP + drachtio `<tls>` on :5066 + `<spammers>` scanner drop + internal-only control socket
- [x] User store migrations hardening (seed + idempotent; Go AutoMigrate in place)
      — `RunSQLMigrations` now tracks every applied file in a `schema_migrations`
      ledger (name + sha256 checksum, `applied_at`). Each unapplied file runs in a
      transaction then stamps the ledger atomically, so restarts skip applied
      files and an edited-after-apply file is rejected (drift detection) instead
      of silently re-running.
- [x] SRTP for media encryption end-to-end — browser leg is already DTLS-SRTP
      (pinned via `rtp_secure_media_inbound=true`). The trunk/MRF leg policy is
      now an exposed knob: `rtp_secure_media` in `docker/freeswitch_configs/dialplan/mrf.xml`
      reads the `mrf_secure_media` global var (`docker/freeswitch_configs/vars.xml`,
      default `true` = behaviour-preserving). Operators set it to `optional`/
      `forbidden` to relax SRTP on the trunk leg without touching the secure
      browser leg. End-to-end SRTP on the trunk still requires a carrier that
      negotiates it — a deployment choice.
- [x] Rate limiting on register/invite — HTTP `rate-limit` middleware **and**
      SIP-level per-IP cap (`SipServer.checkSipRate` → 429 on REGISTER/INVITE,
      tunable via `SIP_RATE_LIMIT` / `SIP_RATE_WINDOW_MS`)
- [~] Horizontal scaling: multiple drachtio instances behind load balancer —
      the code prerequisite (shared registration state) is in place: the
      Redis/Valkey `RegistrationStore` (`src/services/registration/redis.store.ts`)
      lets instances share registrations. Remaining work is pure deployment: a
      SIP-aware load balancer + running N drachtio/engine instances against the
      shared store — no application code change required.

## Go Voice Core (sipgo)

> Trunk **management** (model + CRUD + persistence + connectivity probe) lives in
> the Go API; endpoints are mounted under `/api/g/trunks` and are admin-only
> (`ADMIN_EXTENSIONS` allow-list). **Decision (2026-06-26): the deeper
> SIP-signalling work — periodic REGISTER, in/outbound call routing in Go,
> continuous registration health, config hot-reload, and the Node↔Go re-split —
> is DROPPED. The Node/drachtio engine remains the call path; only trunk
> management lives in Go.**
- [x] Trunk model: `{ id, name, host, port, transport, username, password, callerNumber, prefix, codecs, enabled }`
      (`models.Trunk`; also persists `last_status` / `last_tested_at`. Password is
      stored but never serialized back — the API exposes only `has_password`.)
- [x] REST API endpoints (admin-only, under `/api/g`):
  - `GET /api/g/trunks` — list all trunks
  - `POST /api/g/trunks` — create trunk
  - `GET /api/g/trunks/:id` — get trunk details
  - `PUT /api/g/trunks/:id` — update trunk (omit `password` to keep the stored secret)
  - `DELETE /api/g/trunks/:id` — delete trunk
  - `POST /api/g/trunks/:id/test` — SIP OPTIONS ping (udp/tcp/tls), persists `last_status`
- [x] Health checks: on-demand `POST /trunks/:id/test` SIP OPTIONS probe stores
      `ok`/`unreachable` (continuous registration monitoring is out of scope)
- [x] Database: PostgreSQL for trunk persistence (`trunks` table, AutoMigrated)
- [x] Admin UI: Trunks tab (list / create / edit / delete / test) wired to `goApi.trunks`

## Sound Upload: IVR Normalization (ffmpeg)
> Go API already has `POST /api/g/sounds/upload` + `GET /api/g/sounds/:ext` for
> `caller_tune` / `ringtone`. Extend to `ivr` and normalize audio for FreeSWITCH.
> Use a dedicated **ffmpeg Docker** (separate container/sidecar) rather than
> baking ffmpeg into the Go API image — Go calls it to transcode uploads.
- [x] Add `ivr` to the accepted `type` whitelist in `sound_handler.go`
- [x] Stand up an ffmpeg container (or sidecar service) the Go API can invoke
      — `audio.Transcoder` shells out to the binary at `FFMPEG_PATH` and
      degrades gracefully (503) when absent. ffmpeg ships in the go-api image
      (`server/Dockerfile`), and both compose files now wire `FFMPEG_PATH` +
      `IVR_SOUND_DIR=./uploads/ivr` and bind-mount that dir into
      `./freeswitch_sounds/ivr`, so normalized prompts are readable by the
      FreeSWITCH container at `/usr/share/freeswitch/sounds/ivr`.
- [x] On `ivr` upload: transcode to FreeSWITCH-canonical format
      `ffmpeg -i <in> -ar 16000 -ac 1 -c:a pcm_s16le <ext>_ivr_<ts>.wav`
      (`audio.Transcoder.ToFreeswitchWav` → 16 kHz mono PCM WAV; only the .wav is kept)
- [x] Validate real format by magic bytes (`RIFF`/`WAVE`, `OggS`), not the
      spoofable client `Content-Type`; whitelist output extension to `.wav`
      (`ErrUnsupportedFormat` — validation is by content sniffing, never the header)
- [x] Handle transcode subprocess: timeout, non-zero exit, sanitize paths
      (30s `context.WithTimeout`, fixed arg-vector / no shell, partial output removed on failure)
- [x] Store IVR sounds on a path the **FreeSWITCH** container can read
      (bind mount), since IVR prompts are played server-side by FS — unlike
      caller_tune/ringtone which the browser fetches and resamples itself
      (output dir is `IVR_DIR`, intended to be the FS-shared bind mount)
- [x] Fix IDOR: derive `extension` from the JWT (`c.GetString("extension")`),
      not from `PostForm("extension")` — same ownership fix as voicemail
- [x] Wire the frontend `SettingsScreen` upload to actually POST to the Go
      endpoint (was local-only `URL.createObjectURL`); added `uploadSound` +
      `getSounds` to `go-api.ts` (FormData bypasses JSON `Content-Type`), sends
      snake_case `type` on the wire, and loads persisted sounds on mount
- [x] Expose a delete route — `DELETE /api/g/sounds/:id` (ext from JWT, IDOR
      guard: a sound is only deletable by its owner; best-effort file cleanup).
      Client `goApi.deleteSound` + per-item trash control in `SettingsScreen`

## Do Not Disturb (DND) — ✅ DONE
> When a user enables DND, an inbound call must NOT ring their device. Treat it
> as "no answer" (silent) — never a hard decline/unreachable. Route straight to
> voicemail; fall back to a plain SIP 480 only when voicemail is disabled. DND
> also SKIPS the PSTN-mobile leg and the "person is unavailable" announcement
> (those are for genuine unreachability, not an intentional silence).
- [x] Go: `DND bool` (`column:dnd;default:false`) on `UserSettings` +
      `SettingsResponse` + `SettingsInput`; applied in settings update; `dnd`
      added to the Upsert `DoUpdates` column list so it persists on existing rows
- [x] Node: `dnd?: boolean` on `SipUser`; populated via the settings sync that
      already carries pstn (`COALESCE(dnd,false)` in the `user_settings` loaders,
      `applyPstn(...,dnd)`)
- [x] Node: `InternalHandler` routes `reg && user.dnd` → `routeDoNotDisturb`
      (new on `RouteServices`/`SipServer`): voicemail when
      `config.voicemail.enabled && ivr`, else a silent SIP 480 "Do Not Disturb"
- [x] Records the call as `voicemail` (message left) or `missed` (no message)
- [x] Frontend: `dnd` in settings store/type, `go-api` get/updateSettings, DND
      toggle in `SettingsScreen` persisted to the Go settings endpoint

## Outbound Caller ID — Verified BYON (per-user real number) — ✅ DONE
> **Goal:** a browser→PSTN call presents the *caller's own* real mobile as the
> Caller ID (CLI), not one shared company number. Browser↔browser keeps using the
> **extension** (it never touches the trunk, so no CLI rules apply). The IVR /
> inbound hotline keeps its own **shared** number (toll-free) — intentionally
> separate, no change needed: the dial plan already routes `5000` / `1800*` /
> `800*…` to IVR (`src/services/dialplan.service.ts`), distinct from user calls.
>
> **Why this isn't just "set the From header" — two independent trust layers:**
>   1. *App trust* — the user controls that SIM (who they are to us).
>   2. *Carrier authorization* — the trunk is **allowed** to present that number
>      as `From`. Enforced by the provider + STIR/SHAKEN. **This is the layer that
>      actually decides whether the call goes through.**
> Proving layer 1 alone is not enough: if the number isn't registered as a
> **Verified Caller ID on the trunk account**, the provider rejects it, overrides
> the `From`, or STIR/SHAKEN flags it as spoofed.
>
> **Decision (this iteration): use PROVIDER-NATIVE verification. Do NOT build our
> own SMS OTP sender.** The provider (Twilio *Outgoing Caller IDs* API) places the
> verification call/SMS to the user's number and reads them a code; we just
> confirm it. The number then becomes verified *on our account* → only then may we
> present it. `trunk.sendSms` stays **unused** for this feature. Only **Twilio** is
> wired into the live app today (`src/index.ts`); Telnyx/Plivo/Vonage providers are
> dormant, so BYON starts Twilio-only.

### Data model (Go) — store the verified number + status
- [x] Extend `UserSettings` (`server/internal/models/settings.go`, already holds
      `PstnMobile` + `PstnCountryCode`): add `OutboundCallerId string` (E.164),
      `CallerIdVerified bool` (default false), `CallerIdVerifiedAt *time.Time`, and
      `CallerIdValidationSid string` (the Twilio validation-request id). Mirror the
      first three into `SettingsResponse`.
- [x] Additive migration columns (Go AutoMigrate handles it). Do **not** treat
      `User.Mobile` as "verified for outbound" — it's only the signup number.
- [x] Accept the fields in the settings update handler/service, but keep
      `CallerIdVerified` / `...At` **read-only to the client** — only the verify
      flow may flip them.

### Verification flow (provider-native, NO self-sent SMS)
- [x] Go: `POST /api/g/caller-id/verify/start` — body `{ number, countryCode }`.
      Normalize to E.164, then create a Twilio **Validation Request**
      (`/2010-04-01/Accounts/{Sid}/OutgoingCallerIds`). Twilio calls/texts the
      number with a 6-digit code. Persist the returned `ValidationRequestSid`;
      respond `{ status: "pending" }`. (Twilio speaks/sends the code — we send nothing.)
- [x] Go: `POST /api/g/caller-id/verify/confirm` — Twilio finalizes once the user
      enters the code on the call, so "confirm" really means *re-check status*:
      look up the `OutgoingCallerId` by number; when present → set
      `CallerIdVerified=true`, `CallerIdVerifiedAt=now`, `OutboundCallerId=<number>`.
- [x] Go: `GET /api/g/caller-id` — return `{ number, verified, verifiedAt }`.
- [x] Go: `DELETE /api/g/caller-id` — clear the verified CLI **and** delete the
      Twilio `OutgoingCallerId`, so the user can re-verify a different number.
- [x] Ownership: derive `extension` / `user_id` from the JWT
      (`c.GetString("extension")`), never from the request body (same IDOR fix as
      voicemail/sounds).

### Outbound `From` override (Node SIP path)
- [x] Node: add `outboundCallerId?: string` to `SipUser` (`src/core/types.ts`),
      populated by the existing settings LISTEN/NOTIFY sync that already carries
      mobile/forwarding (`src/services/database.service.ts` → `hydrateUserDetail`).
- [x] `ExternalHandler` (`src/sip/routes/external.handler.ts`) already resolves the
      registered caller — look up that user's `outboundCallerId` and pass it into
      `routeCall(...)` as a new `callerId` argument.
- [x] `TrunkService.routeCall` (`src/services/trunk.service.ts`) currently hardcodes
      `From: <sip:{config.trunk.callerNumber}@host>` — use the passed `callerId`
      when present, else fall back to `config.trunk.callerNumber`.
- [x] **Fallback policy (decide + document):** when a user has **no** verified
      caller ID → **(b) chosen**: fall back to the shared `TRUNK_CALLER_NUMBER`
      (`sanitizeCallerId(callerId) || trunk.callerNumber` in `createOutboundLeg`).

### Frontend
- [x] `SettingsScreen`: a "Caller ID" panel — show the current verified number and
      a "Verify my number" button → calls `/caller-id/verify/start`, then shows
      "Twilio is calling you, enter the code", then a "Done / refresh" that calls
      confirm. Surface the verified / pending / none states.
- [x] Add the endpoints to `go-api.ts`; add the fields to the settings store.
- [x] **N/A by design:** outbound is **not** blocked when the caller ID is
      unverified — the chosen (b) fallback presents the shared `TRUNK_CALLER_NUMBER`
      (`sanitizeCallerId(callerId) || trunk.callerNumber` in `createOutboundLeg`),
      so the call still completes and there is no block to explain. (An optional
      "verify your number to show your own CLI" nudge in the dialer could be added
      later, but it is cosmetic, not a gate.)

### IVR / inbound — unchanged (shared toll-free), note only
- [ ] No change required: IVR keeps its own **shared** business number; the dial
      plan already classifies `5000` / `18\d{8}` / `1800*` / `800*…` as
      `RouteType.IVR` (`src/services/dialplan.service.ts`), separate from per-user
      outbound CLI.

### Guardrails / edge cases
- [ ] STIR/SHAKEN: a verified-but-not-owned number gets ~B-level attestation (fine
      for most; a few carriers may still label the call). Full A-level needs an
      **owned** DID (a larger, separate feature).
- [x] Re-verify on number change; expire/invalidate stale verifications; one
      verified CLI per user. **Implemented (age-based, NO provider re-check):**
      (1) *re-verify on change* — only the verify flow writes the caller-ID
      columns; `StartVerification` always resets `caller_id_verified=false` for
      the new number, and the generic settings update never touches them
      (`server/internal/service/settings_service.go`). (2) *expiry* — a verified
      CLI is valid for `CALLER_ID_VERIFY_TTL_DAYS` (default 90); past that the Go
      status API reports it unverified (`caller_id_service.go` `isStale`/`statusOf`)
      **and** the Node SQL gate drops it from the call path
      (`src/services/postgres/detail.repo.ts` — `caller_id_verified_at` within
      the window), self-healing on the next REGISTER/restart via `settings_changed`
      NOTIFY. No timestamp ⇒ treated as stale. (3) *one CLI per user* — enforced
      structurally by the single `outbound_caller_id` column. **Out of scope (by
      decision):** a provider-side (Twilio `OutgoingCallerIds`) existence re-check
      — would add a per-call/round-trip dependency; time-based expiry is enough.

- [ ] Provider lock-in: verified caller ID is per-provider (Twilio-only until the
      other providers are wired into the live app).
- [x] Rate-limit `verify/start` (anti-abuse — each call triggers a real, billable
      Twilio call/SMS). (60s per-extension cooldown in Valkey:
      `callerid:cooldown:<ext>` → `ErrCallerIDCooldown` / HTTP 429.)

## Call Rate & Cost / Billing System (per-minute rating + CDR cost) — ✅ DONE
> **Goal:** attach a **cost** to every outbound (and optionally inbound) call so
> we can rate calls per-destination, track spend, and (optionally) enforce
> prepaid **balance**. A call is rated on hang-up: `cost = setupFee + ratePerMin ×
> billedMinutes`, where `billedMinutes` is the **billed duration** rounded up to
> the plan's increment (e.g. 60/60 = whole minutes, 1/1 = exact seconds). Two
> rate layers: **buy rate** (what the trunk/provider charges us) and **sell rate**
> (what we charge the user) → the difference is our margin.
>
> **What already exists to build on:**
>   - `call_records` already stores `Duration` (secs), `Direction`, `Status`,
>     `From`/`To`, `StartedAt`/`EndedAt` (`server/internal/models/call.go`) — the
>     raw CDR. We add cost columns to it, no new CDR table needed.
>   - Node already computes duration + writes/upserts the record via
>     `db.logCall` / `db.updateCall` → `CallUpserted` → Postgres write-queue
>     (`src/services/database.service.ts`, `src/index.ts`). Rating hooks in at the
>     same terminal-status update that sets `ended`/`answered`.
>   - Outbound is a single choke point — `ExternalHandler`
>     (`src/sip/routes/external.handler.ts`) + `TrunkService.routeCall`
>     (`src/services/trunk.service.ts`) — ideal for a pre-call balance gate.
>   - Number normalization to E.164 already exists (`formatOutboundUri` /
>     `DialPlanService.normalizeExternal`) → reuse for prefix/rate matching.
>   - The Go `/stats` aggregator (`server/internal/repository/call_repo.go`
>     `Stats`) can be extended to also `SUM(cost)` for the dashboard.

### Data model (Go — system of record)
- [x] New `RatePlan` model (`server/internal/models/rate_plan.go`):
      `{ ID, Name, Currency(size3 'USD'), Default bool, CreatedAt }`. A plan is a
      named collection of destination rates; users are assigned a plan.
- [x] New `Rate` model (`server/internal/models/rate.go`):
      `{ ID, RatePlanID(index), Prefix(size15,index), Description, SellPerMin
      numeric(12,5), BuyPerMin numeric(12,5), SetupFee numeric(12,5) default 0,
      IncrementSecs int default 60, MinSecs int default 0 }`. Match by
      **longest-prefix** on the dialed E.164 (e.g. `91` India, `9180` Bangalore).
- [x] Extend `CallRecord` (`server/internal/models/call.go`): add
      `Cost numeric(12,5) default 0`, `Currency(size3)`, `RatePrefix(size15)`,
      `BilledSecs int`, `RatedAt *time.Time`. Additive — Go AutoMigrate handles it.
      (Node stays the sole WRITER of these too, like the other call columns.)
- [x] (If prepaid) New `UserBalance` model
      (`server/internal/models/balance.go`): `{ Extension(pk/index), Currency,
      Balance numeric(12,4), UpdatedAt }` + a `BalanceTxn` ledger
      `{ ID, Extension(index), Amount(+credit/−debit), Reason, CallID, CreatedAt }`
      so every deduction/top-up is auditable (never just mutate the balance).

### Rate lookup + cost calculation (decide where it runs)
- [x] **Pick the rating owner (document it):** **(a) chosen** — Node rates inline
      at call-end (`RatingService` + `RateSyncListener`): one writer, no extra hop.
      (a) **Node rates inline** at call-end: load rates into memory (like users via
          LISTEN/NOTIFY), compute cost, stamp it on the `CallLog` before the
          upsert. Pros: one writer, no extra round-trip. ← preferred, matches the
          existing in-memory + write-queue pattern.
      (b) **Go rates async**: Node writes the raw CDR, a Go worker rates it after
          the fact. Pros: keeps money math server-side; Cons: second pass, eventual.
- [x] Longest-prefix matcher: given an E.164, find the `Rate` whose `Prefix` is the
      longest leading match (sort prefixes desc by length; or a trie). Unmatched →
      a configurable **default rate** or block (decide).
      (Done in `RatingService`; unmatched → unrated/cost 0.)
- [x] Billed duration: `billedSecs = max(MinSecs, ceil(duration / IncrementSecs) ×
      IncrementSecs)`; `cost = SetupFee + SellPerMin × billedSecs/60`. Round to the
      currency's minor unit; store `BilledSecs` + `RatePrefix` for transparency.
- [x] Only rate **billable** legs: charge on `answered`/`ended`; **zero cost** for
      `missed`/`failed`/`unreachable`/`ringing` (no media). Inbound is usually free
      — make inbound rating opt-in.
      (Rated at the `ended` choke point; external `to` only — internal/inbound free.)

### Pre-call balance gate (only if prepaid is enabled)
- [x] In `ExternalHandler` (`src/sip/routes/external.handler.ts`), before
      `routeCall`: look up the caller's balance + the destination sell rate; if
      `balance < estimatedMinCharge` (setup fee + 1 increment) → reject with a
      spoken "insufficient balance" (reuse `IvrSystem.playUnavailable` style) or a
      SIP `402 Payment Required`/`403`. Mirror the existing toll-fraud gate.
- [ ] **Mid-call cutoff (optional, harder):** compute max affordable seconds from
      balance and arm a timer to tear the call down near the limit (FreeSWITCH
      `sched_hangup` / B2BUA timer). Defer if not needed v1.
- [x] On call-end: debit `UserBalance` by the computed cost inside a txn that also
      writes a `BalanceTxn` row referencing the `CallID` (idempotent on retry —
      guard against double-debit if the upsert runs twice).

### Go API surface (admin rate management + balances)
- [x] CRUD for rate plans + rates (admin-only): `GET/POST /api/g/rate-plans`,
      `GET/PUT/DELETE /api/g/rate-plans/:id`, and nested
      `GET/POST/PUT/DELETE /api/g/rate-plans/:id/rates`. Follow the existing
      handler→service→repository→router layering + `response.OK` envelope.
- [x] Bulk rate import: `POST /api/g/rate-plans/:id/rates/import` (CSV: prefix,
      description, sell, buy, setup, increment) — carrier rate sheets are large.
- [x] Assign a plan to a user: add `RatePlanID` to `UserSettings`
      (`server/internal/models/settings.go`) or a join; default plan when unset.
- [x] Balances: `GET /api/g/balance/:ext`, `POST /api/g/balance/:ext/topup`
      (admin/credit), `GET /api/g/balance/:ext/txns` (ledger). Derive `ext` from
      JWT for self-reads; restrict top-up/rate CRUD to admins.
- [x] Extend `/api/g/stats` (`call_repo.go` `Stats`) with `SUM(cost)` total +
      per-day cost series + cost-by-direction, so spend shows on the dashboard.
      (Added totalCost + currency + per-day bucket cost.)

### Node wiring (rates in memory + stamp cost)
- [x] Load rate plans/rates + the caller's assigned plan into the in-memory store
      and keep them fresh via the existing Postgres **LISTEN/NOTIFY** sync
      (`UserSyncListener`/`SettingsSyncListener` pattern in `src/index.ts`); add a
      `rates` channel so admin edits in Go reflect without a restart.
      (`RateSyncListener` on `rates_changed`; per-user plan threaded into rating
      via `SipUser.ratePlanId` → `RatingService.applyToEndedCall`.)
- [x] Add `cost?`, `currency?`, `ratePrefix?`, `billedSecs?` to `CallLog`
      (`src/core/types.ts`); compute + set them in the same place the terminal
      status is written (`updateCall(callId, { status:'ended', endTime, … })` in
      `src/sip/sip.server.ts` / handlers) so the upsert carries the cost.

### Frontend (admin + user)
- [x] Admin **Rates** screen: manage rate plans + rates table (prefix, desc, sell,
      buy, margin, increment). Added methods to `go-api.ts`.
      (Assign-plan-to-user wired via `UserRatePlanSelect`; CSV import done.)
- [x] Show **cost** per call in the admin Call Logs + user recents (new column),
      and **balance** + recent ledger for the user (if prepaid).
      (Admin Call Logs Cost column + user recents cost done; balance/ledger is
      prepaid-only, deferred.)
- [x] Dashboard (`web/app/control-plane/page.tsx` OverviewTab): add **Total Cost** /
      **Avg Cost per Call** / **Cost over time** cards+chart from the extended
      `/stats` (reuse the recharts setup just added).
      (Total Spend + Avg Cost / Call cards + Spend Over Time area chart done.)

### Guardrails / edge cases
- [x] **Money math = integers or fixed-precision.** Store as `numeric` in
      Postgres; in JS avoid float drift (use minor units / a decimal lib) — never
      bill on `0.1 + 0.2`.
      (Cost columns are `numeric(12,5)`; JS rounds every result via `round5`/
      `round4` so no raw float is ever persisted. A full decimal lib is a later
      hardening if sub-µ precision is ever needed.)
- [x] Currency: single currency v1 (config `BILLING_CURRENCY`); multi-currency +
      FX is a later, separate feature.
- [x] Idempotency: rating must run **once** per call even though `updateCall` can
      fire multiple terminal updates — guard with `RatedAt`/CallID.
      (The wallet **debit** is idempotent: keyed on `(call_id, reason='call')`
      inside the debit txn, so a replayed terminal update never double-charges.)
- [x] Missing rate for a destination → **block or default**, never silently
      free-call premium/international (toll-fraud + revenue leak).
      (Opt-in `BILLING_BLOCK_UNRATED`: when a rate book is loaded, an outbound
      call to an unrated destination is refused with SIP 403 +
      `unrated_destination` audit, in `ExternalHandler` via
      `RatingService.isUnrated`. Off by default so un-priced workspaces still
      call; turn on once the rate book covers every allowed destination.)
- [ ] Rounding/increment policy must match the carrier's so margin isn't negative;
      keep BOTH buy + sell to monitor margin per destination.
      (Operational: per-rate `IncrementSecs`/`MinSecs`/`SetupFee` + buy+sell are
      stored; set them to match each carrier's rate sheet.)
- [x] Inbound/internal (browser↔browser) calls are free by default — only PSTN
      outbound is rated unless explicitly configured.

## Join Microsoft Teams Meeting from Phone/Browser (Audio Conferencing dial-in) — ✅ DONE
> **Goal:** let our phone/browser user JOIN a Microsoft Teams meeting by having
> our server dial the meeting's **PSTN Audio-Conferencing number** and then
> auto-enter the **Conference ID** via DTMF. The user lands in the Teams meeting
> as a regular phone participant — no Teams/Azure license or SDK on our side.
>
> **Why this is the chosen option (vs. Direct Routing / ACS browser SDK):**
>   - Teams **Direct Routing** is the *opposite* feature (it makes Teams use OUR
>     trunk) and needs a Microsoft-**certified** SBC — drachtio/FreeSWITCH are not
>     certified, so it is out.
>   - **ACS Calling SDK** (native in-browser Teams join) is a separate client +
>     Azure subscription + per-minute billing — a much larger project.
>   - **Audio Conferencing dial-in** works on our EXISTING stack TODAY: outbound
>     PSTN via the trunk + FreeSWITCH MRF for media/DTMF. **Cost is on the meeting
>     ORGANIZER's tenant** (they need the Audio Conferencing license that prints
>     the dial-in number), not on us.
>
> **What already exists to build on:**
>   - Outbound PSTN dial: `TrunkService.routeCall` / `formatOutboundUri`
>     (`src/services/trunk.service.ts`) — `srf.createUAC` B2BUA to the trunk.
>   - FreeSWITCH MRF media engine: `IvrSystem` already does
>     `this.ms.connectCaller(req,res)` → `endpoint.speak/play/record` and
>     `endpoint.execute('set', …)` (`src/sip/ivr.system.ts`). DTMF send is the
>     same surface: `endpoint.execute('send_dtmf', '<digits>')`.
>   - `Endpoint.bridge()` / `MediaServer.createConference()` (`src/drachtio-fsmrf.d.ts`).
>   - Toll-fraud gate (caller must be a registered user) in `ExternalHandler`
>     (`src/sip/routes/external.handler.ts`) — reuse the same guard here.

### Trigger / entry point (how a user starts a join)
- [x] **Decide the trigger** (pick one, document it): **chosen** — the browser
      places a normal SIP INVITE to `teams` carrying custom headers `X-Teams-Conf-Id`
      / `X-Teams-Number` (`useSipPhone.joinTeamsMeeting`), detected by
      `TeamsMeetingHandler`; cleaner than encoding data in the dialed string.
      (a) **WS action** (preferred for the browser UI): add a `join_meeting`
          message to `src/websocket/signaling.server.ts` with
          `{ pstnNumber, conferenceId }`; the server originates the call.
      (b) Special dialed string the dial plan recognizes (e.g.
          `**teams*<number>*<confId>#`) parsed in
          `src/services/dialplan.service.ts` → new `RouteType.TeamsMeeting`.
- [x] Frontend: a "Join Teams meeting" panel — fields for **dial-in number** +
      **Conference ID**, OR a single textarea to **paste the meeting invite** and
      auto-extract both (regex e.g. `Phone Conference ID:\s*([\d\s]+)#?` and the
      toll/toll-free number). A "Join" button fires the trigger.

### Server media flow (answer → dial Teams → DTMF the ID → bridge)
- [x] New handler (e.g. `src/sip/routes/teams-meeting.handler.ts`) or an
      `IvrSystem` method modeled on `recordVoicemail`/`playUnavailable`:
      (`TeamsMeetingHandler` + `IvrSystem.joinTeamsMeeting`)
  - [x] `connectCaller(req,res)` to answer the user's A-leg onto a FreeSWITCH
        endpoint (optionally `speak` a "connecting you to the meeting" prompt).
  - [x] Originate the **B-leg** to the Teams dial-in number via the trunk
        (reuse `formatOutboundUri` for E.164 normalization + trunk auth/From).
  - [x] After the B-leg ANSWERS and Teams' IVR prompts, send the Conference ID:
        `endpoint.execute('send_dtmf', '<conferenceId>#')` on the **B-leg toward
        Teams** (append `#`; some flows also need a trailing confirmation key).
  - [x] **Bridge** A-leg ↔ B-leg (`endpoint.bridge(...)`) so the user is in the
        meeting; tear down both legs on either hangup (mirror the
        `uac/uas .on('destroy')` cleanup in `TrunkService.routeCall`).
- [x] **DTMF timing:** Teams won't accept digits until its greeting starts. Either
      wait a fixed delay, or (better) gate on B-leg answer + a short pause before
      `send_dtmf`. Make the pause/`#` behavior configurable.
- [ ] **DTMF transport:** ensure RFC 2833 / telephone-event is negotiated on the
      trunk leg (Teams dial-in expects out-of-band DTMF). Verify the trunk’s
      codec/2833 settings; fall back to inband only if required.

### Config / metadata
- [x] Optional convenience config: a default/known Teams dial-in number per
      region so users only paste the **Conference ID** (the number rarely changes
      per tenant). Keep per-call override. (`TEAMS_DEFAULT_DIALIN`, overridable
      per call via the `X-Teams-Number` header.)
- [x] Outbound CLI on the Teams leg is irrelevant to dial-in (Teams identifies the
      participant by Conference ID, not CLI) — use the shared
      `TRUNK_CALLER_NUMBER`; this is independent of the BYON caller-ID feature.

### Guardrails / edge cases
- [x] **Reuse the toll-fraud gate:** only a **registered** user may trigger a join
      (same check as `ExternalHandler`) so this path can't be abused to dial
      arbitrary/premium numbers. Rate-limit join attempts. (registered-caller
      check + sliding-window per-caller limiter in `TeamsMeetingHandler`.)
- [x] Wrong/expired Conference ID → Teams re-prompts or rejects; add a timeout +
      spoken "couldn't join the meeting" fallback, then hang up cleanly.
      (`joinTeamsMeeting` now tracks a `bridgedAt` timestamp; if the Teams/trunk
      leg drops within `TEAMS_JOIN_FAIL_MS` (default 8s) of bridging, the caller
      hears "Sorry, we could not join the meeting. Please check the conference
      ID and try again." before a clean teardown. Pre-bridge failures keep the
      existing spoken fallbacks; the call is still marked `failed`.)
- [x] International dial-in numbers → normalize via `formatOutboundUri`; allow the
      user to pick the toll vs toll-free number from the invite.
- [x] Record the attempt in call history (`db.logCall`) with a recognizable
      target (e.g. `teams:<confId>`) so it shows in recents/stats.
- [x] **Licensing note (document in UI):** joining works only if the meeting
      ORGANIZER's tenant has **Audio Conferencing** enabled (that's what generates
      the dial-in number + Conference ID). Nothing to license on our side.
      (Shown in `web/app/components/screens/TeamsJoinDialog.tsx`: "Joining
      requires the meeting organizer's tenant to have Audio Conferencing
      enabled (that's what generates the dial-in details).")
- [ ] (Optional, later) Outbound name/announcement: have FreeSWITCH speak the
      caller's name on entry, or DTMF-send a PIN if the meeting requires one.

## Developer API Keys & Click-to-Call Widget — ✅ DONE
> **Goal:** let any third-party website embed a browser-WebRTC "call us" button,
> gated by an **API key bound to allowed domains (Origin) + IP allowlist**, that
> can only dial **one fixed destination**. The widget/package **refuses to load
> on an invalid key**. Two key types: `pk_live_…` (publishable, browser) and
> `sk_live_…` (secret, server-to-server).

### Security model (two enforcement layers we control)
> Background: SIP REGISTER does **existence-only** auth (no password check), so
> the widget can't rely on SIP credentials. Trust is enforced where we own it:
- [x] **HTTP session-mint:** validate publishable key + `Origin` header + real
      client IP, then issue a short-lived (120s) **capability JWT** (`type:'widget'`,
      HS256) scoped to `destination` + `callerId`. (`src/services/apikey.service.ts`,
      `src/core/widget-token.ts`)
- [x] **SIP INVITE enforcement:** browser sends the capability JWT in an
      `X-Widget-Token` header; `handleInvite` verifies it and bypasses the
      `isInviteLegitimate` rejection, then `WidgetHandler` checks the dialed
      number matches `claims.destination` before bridging to the trunk with
      `claims.callerId`. (`src/sip/sip.server.ts`, `src/sip/routes/widget.handler.ts`)
- [x] Secrets stored as **SHA-256 hex** (not bcrypt) so Go (create) and Node
      (verify) both compute it with no shared dependency.

### Go — API key management (owner-scoped, under `/api/g`)
- [x] `api_keys` model/repo/service/handler/router + AutoMigrate
      (`server/internal/models/api_key.go` + repo/service/handler). Owner =
      `c.GetString("extension")` (not admin-gated).
- [x] `GET/POST /api-keys`, `PUT/DELETE /api-keys/:id`. Create generates
      `pk_live_…` + `sk_live_…` and returns the **secret once**.

### Node — widget endpoints (under `/api/n`, key+Origin+IP gated)
- [x] `POST /widget/config` — validate key/Origin/IP → display+connect config
      (used **on load** to validate and render; deny ⇒ widget shows an error and
      never becomes callable).
- [x] `POST /widget/session` — validate + mint the capability token (per call).
- [x] `POST /widget/token` — `Authorization: Bearer sk_…` server-to-server mint.
- [x] `app.set('trust proxy', true)` so `req.ip` is the real client IP behind Caddy.
- [x] `config.widget` (`WIDGET_ENABLED`, `PUBLIC_SIP_WS_URL`, `PUBLIC_ICE_SERVERS`).

### Web dashboard
- [x] `ApiKeysTab.tsx` — create (label / allowed origins / allowed IPs /
      destination / caller ID / daily cap), list, revoke, **one-time secret
      reveal**, and an **Embed dialog** with copyable `<script>` + npm snippets.
      Wired into the admin nav (`go-api.ts` `apiKeys` namespace).

### Widget package (`packages/voice-widget/`, `@enjoys/voice-widget`)
- [x] Vanilla TS + SIP.js. `CallWidget.init({ publicKey, … })`: validates on
      construct (renders the floating button only if valid; exposes a `.ready`
      promise), then on call mints a session and places a guest WebRTC call to the
      locked destination with the `X-Widget-Token` header.
- [x] Two build targets via tsup: npm **ESM/CJS/types** + a self-initializing
      **IIFE** `dist/widget.js` for the one-line `<script data-enjoys-key>` embed.
      `build:cdn` copies `widget.js` into `web/public/` (served at
      `https://<domain>/widget.js`).
- [x] (Optional, later) True PSTN↔PSTN callback bridge for `sk_` originate; publish
      the package to npm.
      - **Bridge:** `IVRSystem.bridgePstnToPstn(trunk, destination, customerNumber,
        { callerId })` (`src/sip/ivr.system.ts`) originates BOTH legs out the trunk
        and anchors each on a FreeSWITCH MRF endpoint (`ms.createEndpoint()` →
        `trunk.createOutboundLeg(srf, …)` → `endpoint.modify(answerSdp)`), then
        `aLeg.bridge(bLeg)`. Rings the LOCKED destination first, then the visitor;
        single-shot teardown on any leg destroy (mirrors `joinTeamsMeeting`).
      - **Endpoint:** `POST /api/n/widget/callback` (`src/http/routes/api.routes.ts`),
        secret-gated (`Authorization: Bearer sk_live_…` via `ApiKeyService.verifySecret`).
        Destination is always the key's locked number (never from the request);
        requires `routeType === 'trunk'`; validates `customerNumber` (E.164-ish);
        enforces the per-key daily cap (`ApiKeyService.capReached`, now public).
        Validates synchronously, originates in the background, returns
        `{ callId, status:'originating' }`.
      - **Client:** `requestCallback({ apiBase, publicKey, secret, customerNumber })`
        exported from `@enjoys/voice-widget` (server-side only — never ship the
        secret to a browser). README documents the flow + a curl example.
      - **Publish:** package built clean (`bun run build`), version bumped to
        `0.2.0`, `prepublishOnly: tsup` added, `npm pack --dry-run` verified
        (7 files, dist + types). NOT yet pushed to npm — needs the maintainer's
        `npm login` + `npm publish` (irreversible; run from `packages/voice-widget/`).

## Working Hours & Availability Routing — ✅ DONE
> **Goal:** centralise the "should this call connect *right now*?" decision in one
> reusable module so SIP/IVR handlers stop hard-coding schedule logic. Two schedule
> layers: a **global business-hours policy** (company open/closed) and **per-user
> availability windows** (a person's working hours). Outside hours the caller hears
> a spoken announcement instead of ringing forever. **Backward-compatible by
> default:** no policy ⇒ always open; no user windows ⇒ always available, so
> existing call flows are unchanged until a schedule is configured.
>
> **Design:** a framework-agnostic, clean/hexagonal module under
> `src/modules/routing/` — `domain` (entities/enums) → `contracts` (repo/provider
> interfaces) → `services` (availability/business-hours/presence/policy) → a
> **pure, side-effect-free** `RoutingDecisionEngine` → `RoutingOrchestrator`
> facade → `infrastructure` (Postgres repos + a presence adapter over the
> registration store). The engine's decision order lives in **one** place:
> company hours → user hours → DND → presence → queue/extension/voicemail.

### Routing module (Node — decision core)
- [x] Module skeleton + domain models/enums (`DecisionType`, `UnavailableReason`,
      `RoutingContext`, `RoutingDecision`) under `src/modules/routing/`
- [x] Pure `RoutingDecisionEngine.decide(ctx, policy)` — deterministic tree, no I/O
- [x] `RoutingOrchestrator.evaluate(ctx)` facade — loads the user profile, builds a
      policy snapshot, calls the engine
- [x] Postgres repositories + `DatabasePresenceProvider` (wraps `isRegistered`);
      missing tables degrade to open/available (no regression)
- [x] Centralised TTS wording in `constants/TtsPrompts.ts` — `ANNOUNCEMENT_PROMPTS`
      maps each `announcementKey` to a `say:` prompt; `announcementText()` strips
      the prefix for callers that re-add it
- [x] **Admin-editable announcement wording** — migration 007 `routing_prompts`
      (key → text); Go CRUD under `/routing-prompts` (read open, write admin-only);
      `RoutingOrchestrator.announcement(key)` resolves override → engine default
      (read at announcement time, fail-open); admin **Announcements** card in
      `HoursTab`. Empty/missing key keeps the shipped default (backward compatible)

### SIP / IVR integration (additive gates, fail-open)
- [x] Internal extension (`internal.handler.ts`): a `PlayAnnouncement` decision
      (company closed / outside user hours) plays the prompt and ends the call
      (`missed`) before the ring/registration logic
- [x] Queue entry (`queue.handler.ts`): pre-enqueue business-hours gate
      (`company_closed`) **+** a distinct no-agents-online gate via
      `QueueService.agentAvailability()` (`no_agents_online`) — "all agents busy"
      stays the existing hold/timeout prompt
- [x] IVR `transfer` node (`ivr.system.ts` `flowTransfer`): an outside-business-hours
      decision plays `company_closed` on the live endpoint and returns the new
      `announced` flow result (leg torn down `missed`) instead of parking on hold
- [x] Every gate wraps the orchestrator in try/catch and logs-and-continues, so a
      routing fault can never break a call

### Schedule storage & admin API (Go — system of record)
- [x] SQL migration `005_routing_hours_and_availability.sql`:
      `business_hours_policies` (single global row: `timezone`, `enabled`),
      `business_hours_windows` (`day_of_week` 0–6, `start_minute`/`end_minute`
      0–1440), `user_availability_windows` (`extension` + windows + `timezone` +
      `enabled`). Models map onto this SQL and are **not** in AutoMigrate (avoids
      GORM type churn; `int16` matches `SMALLINT`).
- [x] `ScheduleRepository`/`Service`/`Handler` + routes under `/api/g`:
  - `GET /business-hours` — read the global policy (authenticated)
  - `PUT /business-hours` — replace timezone + enabled + windows (**admin-only**)
  - `GET /availability/:ext` — read a user's windows (authenticated)
  - `PUT /availability/:ext` — replace a user's windows (**admin-only**)
- [x] All schedule **writes are admin-only** (`ADMIN_EXTENSIONS` allow-list, same
      `requireAdmin` gate as trunks); reads stay open to authenticated users
- [x] Input validation mirrors the SQL CHECK bounds (day 0–6, `0 ≤ start < end ≤
      1440`); empty/disabled ⇒ always open/available; timezone defaults to UTC

### Web dashboard
- [x] Admin **Working Hours** tab (`web/app/control-plane/components/HoursTab.tsx`): a global
      business-hours editor (enable + timezone + weekly windows) and a per-user
      availability editor (pick extension + timezone + windows), with inline bounds
      validation; wired into the admin nav and `goApi.schedule` (`go-api.ts`)

### Docs / follow-ups
- [x] `ARCHITECTURE.md` "Routing & Availability" section (module layers, decision
      order, wiring points, prompt mapping, schedule API) + `ADMIN_EXTENSIONS` env
- [x] `LEARNING.md` §13.1 "Time-based routing" concept section + interview Q&A
- [x] Business-hours **exceptions/holidays** (one-off closed/special days) —
      SQL migration `006_business_hours_exceptions.sql` (`closed_all_day` or a
      special start/end window per date); Go model (`BusinessHoursException` +
      `DateOnly` type)/repo/service with validation + dedupe; Node
      `BusinessHoursService` applies a matching date over the weekly windows
      (upcoming dates only, backward-compatible); admin UI editor in `HoursTab`
      (date + closed-all-day toggle or special hours + note)

## External Meeting Bridging (Zoom CRC)
> **Goal:** Bridge calls directly into Zoom Cloud Room Connector using native SIP interop.
- [ ] **Passcode Collection:** Update `src/sip/ivr/flow-runner.ts` (around line 350) to prompt and collect the Zoom Passcode after collecting the Meeting ID.
- [ ] **Target Assembly:** Construct the target URI as `${meetingId}.${passcode}@zoomcrc.com`.
- [ ] **Secure Bridge Logic:** Implement `joinZoomMeeting` in `src/sip/ivr.system.ts` to bridge the B-leg using TLS (SIPS) and SRTP (`sip_secure_media=true`).
- [ ] **Codec Configuration:** Ensure FreeSWITCH external SIP profiles are configured with valid SSL certificates and support G.711 / G.722 / Opus to negotiate successfully with Zoom.

## IVR Flow Builder — Expansion (templates + new nodes)
> **Goal:** grow the IVR builder (`web/app/control-plane/ivr/`, runtime `src/sip/ivr/flow-runner.ts`)
> with ready-made flow templates and the nodes they need. Templates live in
> `web/app/control-plane/ivr/ivr.templates.ts`; node metadata in `ivr.constants.ts`; runtime
> kinds in `src/sip/ivr/flow.types.ts`.

### Fix builder ↔ runtime drift (do first)
- [ ] **`ai_agent` node doesn't execute** — builder offers it but `runFlow` has no
      `ai_agent` case (falls to `default` → `error`). Wire it to the existing
      media-stream AI agent (`agentId` stream param, `resolveAgentConfig` in `src/index.ts`).
- [ ] **`custom` condition variable is always false** — add a runtime variable store
      (`vars` map) in `runFlow` and let `condition` / prompts read from it.
- [ ] **Time conditions use server clock** — route `time_of_day` / `day_of_week`
      through `BusinessHoursService` (timezone + holiday exceptions).

### Flows that work with today's nodes (add as templates)
- [ ] **Business hours routing** — open → main menu; closed/holiday → voicemail
- [ ] **Sales / Support / Billing menu** — 1/2/3, 0 = operator
- [ ] **VIP routing** — caller-ID condition → senior agent, else normal menu
- [ ] **Voicemail to email** — voicemail → email node to the team

### New nodes needed (unlock the flows below)
- [ ] **Collect input** — capture digits into a named variable (min/max length, terminator key)
- [ ] **Set variable** — store/compute a value for later nodes
- [ ] **HTTP / webhook** — call an API, map JSON response to variables, branch on success / fail / timeout
- [ ] **Business hours** — branch open / closed / holiday via `BusinessHoursService`
- [ ] **Queue** — send caller to an ACD queue (reuse `queue.handler.ts`) with hold music
- [ ] **Callback** — "press 1 to be called back" instead of waiting
- [ ] **Sub-flow / goto** — reuse another flow (add a loop guard beyond `MAX_HOPS`)
- [ ] **Language select** — pick language once; prompts follow it
- [ ] **SMS** — text a link/confirmation (see `features/FEATURE_SMS.md`)
- [ ] **Speech input** — accept spoken answers via STT (reuse AI agent STT)

### Flows that depend on the new nodes
- [ ] **Support queue with callback** (Queue + Callback)
- [ ] **Appointment booking / reminder** (Collect input + HTTP + SMS/email)
- [ ] **Order / account status lookup** (Collect input + HTTP + Play)
- [ ] **Payment reminder** — play amount; 1 = pay, 2 = agent (HTTP + Menu)
- [ ] **Post-call survey** — rate 1–5, store score, email low scores (Collect input + HTTP/email)
- [ ] **Language selector flow** (Language select)
- [ ] **AI receptionist** — AI agent answers, hands off to human when needed (AI agent node)
- [ ] **After-hours emergency** — announcement; 9 rings on-call number (Business hours + Transfer)
- [ ] **Department directory** — dial by name / extension then transfer (Collect input + Transfer)
- [ ] **Meeting dial-in** — Zoom / Meet / Teams (see Zoom CRC section above)

### Builder & tooling
- [ ] Draft / publish with version history (today saves go live via Redis cache)
- [ ] Simulator: fake caller ID, time of day and API responses (`FlowSimulator.tsx`)
- [ ] Per-node analytics (visits, drop-off, avg time)
- [ ] Graph linter on save (dead ends, unmapped digits, unreachable nodes, cycles)
- [ ] Prompt variables (`${customer_name}`) in TTS prompts via `substituteVars`
