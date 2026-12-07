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
- [ ] **Queue** — send the caller to an ACD queue with hold music
- [ ] **Callback** — "press 1 to be called back" instead of waiting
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
- [~] **AI receptionist** — AI agent answers, hands off to a human when needed
      (`ai_concierge` template exists; hand-off needs agent tools — see AI
      Voice Agents below)
- [ ] **After-hours emergency** — announcement; 9 rings the on-call number
- [ ] **Department directory** — dial by name / extension, then transfer
- [ ] **Meeting dial-in** — Zoom / Meet / Teams template (`meeting_join` node)

### Builder & tooling
- [ ] Draft / publish with version history (today saves go live via the Redis cache)
- [ ] Simulator: fake caller ID, time of day and API responses (`FlowSimulator.tsx`)
- [ ] Per-node analytics (visits, drop-off, avg time)
- [ ] Graph linter on save (dead ends, unmapped digits, unreachable nodes, cycles)

## Speech Layer — TTS & STT as standalone services
> **Goal:** TTS and STT are their own reusable services, separate from the AI
> agent. IVR prompts, system phrases, voicemail, live transcription and the
> agent's **pipeline** mode use them. The agent's **realtime** mode does not
> use them at all (see AI Voice Agents below).
>
> **IVR without AI:** a user building a plain IVR (no AI agent) still needs TTS
> for its prompts, and picks the engine themselves — **Kokoro** (self-hosted,
> free, the default) or a **cloud TTS** (Cartesia / Deepgram / Sarvam /
> Speechmatics). Either way the prompt is rendered once to a cached WAV and
> FreeSWITCH plays the file.
>
> **Today — two TTS paths that share no providers:**
>   - **FreeSWITCH prompts:** `say:` text → Kokoro render on the API
>     (`server/internal/tts/kokoro.go`, `service/tts_service.go`,
>     `POST /internal/tts/render`) → cached `ivr/tts/<hash>.wav` on the
>     FS-shared sound dir (`engine/prompt`) → FS plays the file. Fallback: FS's
>     own `say:` (Piper via `tts_commandline`).
>   - **Agent voice on cloud streams:** `engine/tts` (Deepgram / Sarvam /
>     Speechmatics → 8 kHz PCM), used only on Twilio/Plivo streams. Agents on
>     FreeSWITCH calls ignore their `ttsProvider` and always speak through
>     Kokoro/Piper (`ivrcall/media.go` `agentVoice.Say`).
>   - STT (`engine/stt`: Vosk / Deepgram / Speechmatics) is already standalone
>     and shared by live transcription and agents.

### TTS
- [ ] One provider registry for both paths: `kokoro`, `deepgram`, `sarvam`,
      `speechmatics`, **`cartesia`**; Piper stays the FS-side last fallback.
      One interface: `Synthesize(ctx, text, voice, language) → PCM + rate`.
      Fold `internal/tts` (Kokoro) into `engine/tts`.
- [ ] **Cartesia** (Sonic) provider: HTTP bytes endpoint for file renders,
      WebSocket for streaming agent replies; raw `pcm_s16le` at 8/16 kHz.
      `CARTESIA_API_KEY`; voice id chosen per agent / phrase.
- [ ] Render any provider to FreeSWITCH: PCM → WAV → existing
      `audio.Transcoder.ToFreeswitchWav` (16 kHz mono) into `ivr/tts/`.
      Cache key must include the provider —
      `TtsHash(provider + ":" + voice, text)` (today voice + text only).
- [ ] **TTS choice per IVR flow:** flow settings in the IVR builder pick the
      provider (Kokoro or a cloud TTS) + voice; optional per-prompt override in
      `PromptEditor.tsx`; unset → workspace default (Kokoro). Stored on the
      flow; `PrewarmGraph` and the per-call `say-once:` renders use the flow's
      provider + voice. Piper stays the last fallback.
- [ ] Agents on FreeSWITCH calls speak in their chosen voice: `agentVoice.Say`
      renders through the agent's provider (ephemeral cache) and plays the
      file; Kokoro → Piper stays the fallback.
- [ ] `GET /api/g/tts/voices?provider=` (voice list) and
      `POST /api/g/tts/preview` (text + provider + voice → audio). Admin-only
      and rate-limited — cloud providers are billable.

### STT
- [ ] **`cartesia`** (Ink, streaming) provider in `engine/stt`, next to Vosk /
      Deepgram / Speechmatics; add to `AiAgentSttProviders` + dashboard.
- [ ] Partial results + speech-start events on `stt.Session` (today only
      finished utterances) — needed for faster agent barge-in.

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

## AI Voice Agents — Pipeline vs Realtime (Gemini, Cartesia)
> **Goal:** we support **both** modes side by side; each agent picks one:
>   - **Pipeline** (`mode: "pipeline"`): caller audio → STT → LLM (text) →
>     TTS → caller. Each stage is a swappable provider from the Speech Layer.
>     **Cartesia** fits here: Sonic TTS + Ink STT with any LLM (e.g. Gemini).
>   - **Realtime** (`mode: "realtime"`): caller audio ↔ one speech-to-speech
>     model session (audio in, audio out, built-in turn-taking and barge-in).
>     No separate STT / LLM / TTS. First provider: **Gemini Live API**
>     (`GEMINI_API_KEY`; model id from config, not hard-coded).
>
> **Code status:** the Go engine runs pipeline (`engine/agent/agent.go`): STT
> finals → `llm.Respond` (whole reply, no streaming) → `Voice.Say`. Providers —
> STT: speechmatics / deepgram / vosk; LLM: openai / gemini; TTS: sarvam /
> deepgram / speechmatics. Runs on IVR `ai_agent` nodes (FreeSWITCH) and
> Twilio/Plivo streams. Realtime is the Go work below (`src/agents/gemini` is
> only a Node Gemini Live sample, not wired).

### Audio back into FreeSWITCH (existing `freeswitch-audiostream` image)
> The image (`docker/freeswitch-audiostream/`) already streams caller audio
> **out** to the engine. Its README notes the build is the **community**
> `mod_audio_stream`, which does not play audio back into the call.
- [ ] **Pipeline:** speak by rendering each reply (sentence by sentence) to a
      WAV and playing it on the channel (`uuid_broadcast`) — works on the
      image as built.
- [ ] **Realtime:** needs continuous playback — enable bidirectional
      `streamAudio` (the module's commercial edition, free up to 10 concurrent
      channels) in the same image, then the engine sends the model's PCM back
      on the same WebSocket. Image change = infra, needs your OK.
- [ ] Twilio/Plivo streams are already two-way (`mediastream.Output.Play/Clear`)
      → realtime can ship there first, no image change.

### Data model + API
- [ ] `AiAgent.Mode` (`pipeline` default | `realtime`) + `RealtimeProvider`,
      `RealtimeModel`, `RealtimeVoice` (`server/internal/models/ai_agent.go`);
      additive migration, existing agents stay `pipeline`.
- [ ] Per-mode validation in `ai_agent_service.go`: pipeline needs STT / LLM /
      TTS; realtime needs only the realtime fields.
      `AiAgentRealtimeProviders = ["gemini"]`; add `cartesia` to the STT + TTS
      lists.
- [ ] `store.AgentProfile` carries the mode + realtime fields.

### Engine layout (modes kept apart)
- [ ] `engine/agent` = mode router only: loads the profile, starts a pipeline
      or realtime conversation behind the same `mediastream.Consumer`
      (Audio / Close) — IVR and cloud-stream wiring unchanged.
- [ ] `engine/agent/pipeline` — today's conversation loop, moved as is.
- [ ] `engine/agent/realtime` — `Session` interface: `SendAudio(pcm)` +
      callbacks for audio out, transcripts (caller/agent), interrupted, tool
      call, end. One goroutine per call for the provider socket, small
      buffers, no per-frame allocations.
- [ ] Gemini Live provider: WebSocket session; system prompt, voice, language
      in setup; resample 8 kHz ↔ provider rates; "interrupted" →
      `Voice.Interrupt` (`Clear` / `uuid_break`); transcripts → `Lines`
      (live transcript feed + `call_transcripts`).
- [ ] (Later) OpenAI Realtime as a second realtime provider.

### Shared agent features (both modes)
- [ ] Tools: transfer to extension / queue / human, hang up, webhook lookup —
      unlocks the IVR "AI receptionist" hand-off.
- [ ] Silence timeout, max call length, spoken goodbye + hangup by the agent.
- [ ] Per-call usage (STT/TTS seconds, LLM tokens, realtime minutes) on the
      call record, for cost.

### Pipeline-mode improvements
- [ ] Stream LLM replies and speak sentence by sentence (lower first-audio
      latency); streaming TTS (Cartesia / Deepgram) on two-way streams.
- [ ] Barge-in on speech start / partials, not on the finished utterance.

### Dashboard + docs
- [ ] `AiAgentsTab.tsx`: mode switch first; pipeline shows STT / LLM / TTS
      pickers, realtime shows provider / model / voice only. Voices from
      `/tts/voices`, "Test voice" via `/tts/preview`.
- [ ] `AI_AGENT_SETUP.md`: both modes, keys (`GEMINI_API_KEY`,
      `CARTESIA_API_KEY`), and the FreeSWITCH audio decision.
