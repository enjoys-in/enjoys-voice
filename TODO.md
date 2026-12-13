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
- [ ] Prepaid cutoff works per call: two calls at once from one payer can
      each spend the whole balance. Untested on a live call.
- [ ] Rounding/increment policy must match each carrier's so margin isn't
      negative. Operational: set per-rate `IncrementSecs` / `MinSecs` /
      `SetupFee` + buy/sell from each carrier's rate sheet.

## Call Queues (ACD)
> Queues live in `call_queues` / `call_queue_members` (Control Plane →
> Queues, admin `/api/g/queues`); `QUEUES` env is only imported once into an
> empty table. Engine: `engine/queues` (catalog reloads on
> `acd:config:version`), `engine/acd` (Valkey state), `ivrcall/queue.go`
> (hold, announcements, overflow), `ivrcall/queue_callback.go` (callbacks).
> History in `queue_calls`.
- [ ] Untested on a live call: ring-all, position/wait announcements,
      callback placement (agent first, then customer), overflow to a flow.
- [ ] Agents on a direct (non-queue) call still count as free to the queue.

## Routing
> Rules have caller and time conditions and a priority. Ring groups,
> follow-me, a company block list and reject-anonymous are in.
- [ ] Untested on a live call: ring groups (both strategies, external
      members, no-answer destinations), follow-me, 433/603 screening.
- [ ] Ring groups answer the caller and play ringback while members ring;
      forking the INVITE unanswered would avoid early billing.
- [ ] Old `ai_agent` rules still exist in the DB; only voicehook reads them.

## Transfer
> SIP REFER (RFC 3515, Replaces RFC 3891, RFC 5589 flows) works on calls
> bridged on FreeSWITCH: queue, ring group and IVR transfers, and
> extension calls with `ANCHOR_INTERNAL_CALLS=true`. Users can transfer to
> extensions, phone numbers (billed to them), IVR flows, queues, ring
> groups and park slots. Park: transfer to 700 (first free slot) or
> 701-720; dial the slot to pick up; after `PARK_TIMEOUT` the parker is
> rung, then their voicemail. The IVR transfer node takes a phone number
> (billed to the flow owner) or a mailbox.
- [ ] Untested on a live call: blind and attended REFER from desk phones
      and SIP.js, NOTIFY sipfrag handling, park/pickup across engines.
- [ ] Direct (not anchored) extension calls still answer REFER with 405.
- [ ] Attended transfer finds the consult call only on the same engine.
- [ ] Park needs every engine on the same FreeSWITCH (pickup uses
      `uuid_bridge`).
- [ ] Web softphone still transfers through conference rooms; it could
      use SIP.js REFER instead.

## Conference
> Today: Redis rooms (`engine/rooms`) with PIN, lock, mute / deaf, host
> hand-over, member cap and PIN lockout. Server-side recording through
> `confcontrol`. IVR `conference_join` node; dialling `conf<room>`;
> softphone controls.
> Rooms have options (`maxMembers`, `announce` names, `waitHost` with hold
> music, `quiet` = no join/leave tones). Inviting a phone number dials it
> through the trunk, billed to the inviter. Booked rooms
> (`scheduled_conferences`) open from 10 min before start. Recordings are
> listed in `conference_recordings`; the API reads the files from
> `CONFERENCE_RECORDINGS_DIR`. Control Plane → Conferences (admin).
- [ ] Untested on a live call: tones, name announcement (deleted through
      FreeSWITCH `system rm`), host wait, dial-out, booked rooms.
- [ ] Host wait polls Valkey every 2s; the hold music file plays once.
- [ ] `.env.example`: add `CONFERENCE_RECORDINGS_DIR` (API side).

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
- [ ] Condition node: `business_hours` (open / closed / holiday) and
      `holiday` exist; `time_of_day` / `day_of_week` still ignore holidays.

### Templates that work with today's nodes
- [ ] **Sales / Support / Billing menu** — 1/2/3, 0 = operator
- [ ] **VIP routing** — caller-ID condition → senior agent, else normal menu
- [ ] **Voicemail to email** — voicemail → email node to the team

### New nodes
- [ ] **Language select** — pick a language once; prompts follow it
- [ ] **SMS** — text a link/confirmation (see `features/FEATURE_SMS.md`)
- [ ] **Speech input** — accept spoken answers via STT (reuse the standalone
      `engine/stt` providers — see Speech Layer below)
- [ ] Sub-flow loop guard: `goto_flow` loops are capped only by the shared
      `maxHops` = 50 (`engine/ivr/runner.go`)

### Templates that need the new nodes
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
      `WHATSAPP_API_URL`; mark `QUEUES` as a one-time import.
https://github.com/voxcom-us/mod_audio_stream

This is what I spent the last days on (SIP Phone <> FreeSWITCH (mod_audio_stream) <> WS Server (Google Gemini Live Model).

I started with this fork of `mod_audio_stream` (open-source, not freemium) that already contains bi-directional audio.

I then added a few things to the package:

Support for different input/output sample rates based on channel vars (`mod_audio_stream` resamples input to 16KHz and output (from WS) comes in at 24KHz and gets resampled correctly - these are the rates Gemini uses)

Ring buffer that holds all the audio responses from the WS and plays them back in real time (AI models like to dump the whole audio response (10-20sec) within 1-2 sec, leaving the responsibility to play it in real time with you).

Automatic playback of the buffer as soon as it comes in.

Support for sending commands via WS as JSON packages. For example:

Commands for Hangup, Redirect etc. (has to be executed by your ESL controller though)

Barge-in command that clears the playback buffer as soon as the AI signals that the user started talking (so the AI shuts up).

Not in the package, but ofc an ESL controller that listens to FreeSWITCH events and then executes commands (connect to current WS server, hangup, redirect, etc).

Just pour some money into Claude Opus to iterate on that. Works smooth like butter now!