# Enjoys Voice - TODO (pending only)

> Only open work is listed here; finished work lives in git history.
> `[~]` = partly done. See [LEARNING.md](LEARNING.md) for a guide to what already exists.
> New call features go into the Go engine/API (`server/`); Node `src/` is frozen, reference only.

## Production
- [~] Horizontal scaling: multiple drachtio/engine instances behind a load
      balancer. Shared registrations already work through the Redis/Valkey
      store; what remains is deployment only (a SIP-aware load balancer + N
      instances against the shared store).

## Outbound Caller ID (BYON)
- [ ] STIR/SHAKEN: a verified-but-not-owned number gets ~B-level attestation
      (some carriers may still label the call). Full A-level needs an **owned**
      DID — a separate, larger feature.
- [ ] Provider lock-in: caller-ID verification is Twilio-only (Outgoing Caller
      IDs API); add the other providers when needed.

## Billing
- [ ] **Mid-call cutoff (prepaid):** compute the max affordable seconds from
      the balance and hang up near the limit (FreeSWITCH `sched_hangup` or an
      engine timer) — in the Go engine.
- [ ] Rounding/increment policy must match each carrier's so margin isn't
      negative. Operational: set per-rate `IncrementSecs` / `MinSecs` /
      `SetupFee` + buy/sell from each carrier's rate sheet.

## Call Queues (ACD)
> Today: queues come from the `QUEUES` env (`engine/acd`). Agents are
> registered extensions. Strategies: longest-idle, round-robin, sequential.
> `QueuesTab.tsx` shows live stats and can pause or unpause agents. Callers
> reach a queue by dialling `queue<id>`, or from an IVR `transfer` node whose
> department matches a queue id.
- [ ] Queue model, API and Control Plane CRUD (name, members, strategy) to
      replace the `QUEUES` env.
- [ ] Per-queue hold music, ring timeout and max wait (today one global
      `QueueConfig`).
- [ ] Ring-all strategy.
- [ ] Position and estimated-wait announcements while the caller holds.
- [ ] Overflow destination for direct `queue<id>` calls when the wait times
      out (extension, voicemail, another queue or a flow).
- [ ] Callback offer while waiting ("press 1 to be called back"). The caller
      keeps their place in the queue.
- [ ] Agent wrap-up time after each call.
- [ ] Caller priority (VIP) and agent skills.
- [ ] Historical stats per queue and per agent: abandon rate, average answer
      time, service level.

## Routing
> Today: an inbound DID goes to an extension or an IVR flow. Routing rules
> match all numbers or one exact number, and send the call to ivr, extension,
> pstn or voicemail. Business hours are global (timezone and holidays).
> Each extension has forwarding (busy / no answer / unavailable), a block
> list, DND and a mobile fallback.
- [ ] Routing rule conditions: time of day / business hours, caller ID
      (prefix or list), and a priority order.
- [ ] Ring groups (simultaneous or sequential) with a no-answer destination.
- [ ] Follow-me: an ordered list of numbers (today one mobile fallback).
- [ ] Company-wide block list; option to reject anonymous callers.
- [ ] `ai_agent` rule destination: the API accepts it but
      `dispatch.applyRule` ignores it. Reject it in the API.

## Transfer
> Today: the IVR `transfer` node rings a registered extension. The transfer
> is blind; "attended" only means screening (the callee presses 1 to accept).
> A department goes to its queue. The softphone does blind and warm transfer
> through conference rooms (`signal/conference.go`), and hold / resume.
- [ ] SIP REFER (RFC 3515, Replaces RFC 3891, flows per RFC 5589) so desk
      phones and SIP clients can transfer.
- [ ] Attended transfer with a consult step: talk to the target privately,
      then complete the transfer or return to the caller.
- [ ] IVR transfer to external / PSTN numbers (caller-ID policy and billing).
- [ ] Transfer straight to a mailbox (today the "unavailable" branch goes to
      a voicemail node).
- [ ] Call park and pickup: park slot, retrieve by code, return to the
      parker on timeout.

## Conference
> Today: Redis rooms (`engine/rooms`) with PIN, lock, mute / deaf, host
> hand-over, member cap and PIN lockout. Server-side recording through
> `confcontrol`. IVR `conference_join` node; dialling `conf<room>`;
> softphone controls.
- [ ] Dial out to PSTN numbers to invite them (today extensions only).
- [ ] Join and leave tones; optional recorded-name announcement.
- [ ] Hold music until the host joins.
- [ ] Member cap per room (today one global `MaxMembers`).
- [ ] Control Plane Conferences tab: live rooms with roster and controls,
      scheduled rooms, recordings.

## Recording & Voicemail
- [ ] Server-side call recording per flow, queue or extension (today 1:1
      calls are recorded only in the browser). Set retention; play back in
      the Calls tab.
- [ ] Voicemail to email, with the WAV and transcript attached.

## IVR Flow Builder
> Builder: `web/app/control-plane/ivr/` (templates in `ivr.templates.ts`, node
> metadata in `ivr.constants.ts`). Runtime: Go `server/internal/engine/ivr/`
> (nodes registered in `runner.go`).

### Runtime fixes
- [ ] **Time conditions use the server clock** — `conditionNode` calls
      `evaluate(…, time.Now())`; `time_of_day` / `day_of_week` should use the
      business-hours timezone (+ holiday exceptions).

### Templates that work with today's nodes
- [ ] **Sales / Support / Billing menu** — 1/2/3, 0 = operator
- [ ] **VIP routing** — caller-ID condition → senior agent, else normal menu
- [ ] **Voicemail to email** — voicemail → email node to the team

### New nodes
- [~] **Queue** — a dedicated node with a queue picker, max wait and an
      overflow branch (today: a `transfer` node with department = queue id)
- [ ] **Callback** — the node form of the queue callback offer (see Call Queues)
- [ ] **Language select** — pick a language once; prompts follow it
- [ ] **SMS** — text a link/confirmation (see `features/FEATURE_SMS.md`)
- [ ] **Speech input** — accept spoken answers via STT (reuse the standalone
      `engine/stt` providers — see Speech Layer below)
- [ ] Sub-flow loop guard: `goto_flow` loops are capped only by the shared
      `maxHops` = 50 (`engine/ivr/runner.go`)

### Templates that need the new nodes
- [ ] **Support queue with callback** (Queue + Callback)
- [ ] **Appointment booking / reminder** (Collect + Webhook + SMS/email)
- [ ] **Order / account status lookup** (Collect + Webhook + Play)
- [ ] **Post-call survey** — rate 1–5, store score, email low scores
- [ ] **Language selector flow** (Language select)
- [ ] **After-hours emergency** — announcement; 9 rings the on-call number
- [ ] **Department directory** — dial by name / extension, then transfer
- [ ] **Meeting dial-in** — Zoom / Meet / Teams template (`meeting_join` node)

### Builder & tooling
- [ ] Draft / publish with version history (today saves go live via the Redis cache)
- [ ] Simulator: fake caller ID, time of day and API responses (`FlowSimulator.tsx`)
- [ ] Per-node analytics (visits, drop-off, avg time)
- [ ] Graph linter on save (dead ends, unmapped digits, unreachable nodes, cycles)

## Speech Layer — TTS & STT as standalone services
> **Goal:** TTS and STT are reusable services for IVR prompts, system
> phrases, voicemail and live transcription.
>
> **IVR without AI:** a user building a plain IVR (no AI agent) still needs TTS
> for its prompts, and picks the engine themselves — **Kokoro** (self-hosted,
> free, the default) or a **cloud TTS** (Cartesia / Deepgram / Sarvam /
> Speechmatics). Either way the prompt is rendered once to a cached WAV and
> FreeSWITCH plays the file.
>
> **Today:** one TTS registry in `engine/tts` (kokoro, cartesia, deepgram,
> sarvam, speechmatics). `POST /internal/tts/render` takes an optional
> provider + voice, the cache key includes the provider
> (`cache.TtsHashFor`), and `prompt.Cache.ResolveWith` renders with a chosen
> provider. `GET /api/g/tts/providers`, `/tts/voices`, `POST /tts/preview`
> exist. STT (`engine/stt`): vosk, deepgram, speechmatics, cartesia. Each IVR
> flow picks its voice (`ivr_flows.tts_provider/tts_voice`, builder toolbar)
> and a prompt may override it; the engine carries the choice as
> `say@provider/voice:text`. Engine system phrases (transfer failed, queue,
> voicemail default greeting, …) still use the workspace default — see
> Prebuilt Phrases.

### TTS
- [ ] Decide: `/tts/voices` + `/tts/preview` are open to every signed-in user
      (preview rate-limited 10/min per extension); make them admin-only?
- [ ] Sarvam still uses `bulbul:v2`; its docs now cover only `bulbul:v3` /
      `bulbul:v4-flash` (update model + curated voices).
- [ ] Render endpoint has no language yet (Sarvam renders default to
      `en-IN`) — needed for per-language prompts.

## Prebuilt Phrases → TTS → FreeSWITCH
> **Goal:** every fixed system announcement is a named phrase, rendered ahead
> of time with a chosen TTS voice and played by FreeSWITCH from a WAV — one
> consistent voice, no render delay during the call.
>
> **Today** the texts are hard-coded across the engine:
> `engine/extension/extension.go` (offline / busy / no answer / company closed
> / off schedule), `engine/ivrcall/media.go` (voicemail greeting, transfer
> failed, company closed), `ivrcall/queue.go`, `ivrcall/ring.go`,
> `ivrcall/teams.go`, `ivrcall/callback.go`, `engine/queues/route.go`,
> `engine/ivr/nodes_core.go` + `nodes_call.go` + `nodes_conference.go` (node
> default prompts), `voicehook/handler.go`. Only the routing announcements are
> editable today (`routing_prompts`, migration 007).

- [ ] Phrase catalog in one package (e.g. `server/internal/engine/phrases`):
      stable key (`callee.busy`, `callee.offline`, `voicemail.greeting`,
      `queue.timeout`, …) → default text. Every call site above reads from it.
- [ ] Storage: generalize `routing_prompts` into `phrases` (key, language,
      text, tts provider, voice, rendered hash, updated_at) — additive
      migration; existing routing overrides carry over.
- [ ] Pre-render on startup and on every phrase/voice change through the TTS
      service (static cache, like `PrewarmGraph`); the engine plays
      `ivr/tts/<hash>.wav` directly. Missing render → `say:` fallback, never
      silence.
- [ ] Workspace default TTS provider + voice for phrases (env default,
      admin-editable).
- [ ] Per-language variants (ties into the IVR "Language select" node).
- [ ] Go API (admin): `GET /api/g/phrases`, `PUT /api/g/phrases/:key`,
      `POST /api/g/phrases/:key/render`, `POST /api/g/phrases/render-all`.
- [ ] Control Plane **Phrases** page: list, edit text, pick provider/voice,
      play preview, re-render, reset to default.
- [ ] (Optional) Play on a live call: internal
      `POST /internal/calls/:id/say` (text or phrase key → render →
      `uuid_broadcast` the WAV) for operators / automations.

## AI Voice Agents — frozen
> Scope decision: this is an IVR product. The basic AI agent (pipeline +
> Gemini Live realtime, agent form, IVR `ai_agent` node) is good enough — no
> further AI agent work is planned.

## Docs
- [ ] `.env.example`: add `CARTESIA_*`, `TTS_PROVIDER`, `WHATSAPP_OTP_API_KEY`,
      `WHATSAPP_API_URL`.
