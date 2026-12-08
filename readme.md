# Enjoys Voice — WebRTC Phone System

An IVR-first phone system: browser and mobile softphones, a visual IVR flow builder,
call queues, routing rules, ring groups, SIP transfer and call park, conference rooms,
voicemail, recording and SIP trunking for PSTN with prepaid billing. Third-party sites can embed an API-key-gated
**click-to-call widget** (`@enjoys/voice-widget`) for browser WebRTC calls to a fixed destination.

## Screenshots

**Control Plane** — live engine metrics (active calls, max concurrency, peak inbound channels, outbound CPS) plus last-N-days call volume, connection / abandon rates, spend, and the Calls-Over-Time and Status-Breakdown charts.

![Control Plane](images/dashbord.png)

**IVR Flow Builder** — drag-and-drop call-flow canvas, persisted in Postgres. Shown here with the experimental **Send email** node that fires an email through a connector when a call reaches the block.

![IVR Flow Builder](images/ivr.png)

**Settings** — per-user profile, display name, Do Not Disturb, and audio preferences (caller tune, ringtone, DTMF tones).

![Settings](images/settings.png)

**Dial Pad** — DTMF keypad for placing WebRTC calls to extensions or PSTN numbers, with audio and video call buttons.

![Dial Pad](images/keypad.png)

**Recents** — recent call history grouped by day, with direction / voicemail icons and timestamps.

![Recents](images/recents.png)

## Architecture

A **Go backend** owns everything: a Go **call engine** (`server/cmd/engine`) drives
drachtio (SIP) and FreeSWITCH (media), and the Go **REST API** (`server/`) owns auth,
durable data and the browser signalling socket. Two clients talk to them — a Next.js
PWA (`web/`) and a Flutter softphone (`mobile/`). Postgres is the shared database;
Valkey is the shared cache and the live state store (registrations, queues, rooms,
park slots).

> The original Bun/TypeScript engine in `src/` is **frozen** and kept for reference
> only. New call features go into the Go engine.

```
                         ┌─────────────────────────────┐
                         │   Browser PWA / Flutter app │
                         │   SIP.js · WebRTC · Zustand │
                         └───┬───────────────┬─────────┘
            SIP over WS:5065 │               │ HTTP + WS (/api/g, /api/g/signal)
                             ▼               ▼ :3003
            ┌───────────────┐        ┌────────────────────┐
            │   Drachtio    │        │   Go REST API      │
            │  SIP proxy    │        │  auth · CRUD ·     │
            │  5060 / 5065  │        │  signalling socket │
            └───────┬───────┘        └─────────┬──────────┘
            TCP:9022│                          │ /internal/* (key)
                    ▼                          ▼
            ┌────────────────────────────────────────────┐
            │   Go call engine (server/cmd/engine) :3006 │
            │   routing · IVR · queues · ring groups ·   │
            │   transfer/park · conferences · voicemail  │
            │   · PSTN + billing                          │
            └───────┬────────────────────────┬───────────┘
          ESL 8021 /│ 8086                   │
                    ▼                        ▼
            ┌──────────────┐      ┌─────────────────────┐
            │  FreeSWITCH  │      │ Postgres · Valkey    │
            │    media     │      │ (shared by API and   │
            └──────────────┘      │  engine)             │
                                  └─────────────────────┘
```

### Who owns what

| Concern | Service | Port |
|---|---|---|
| Auth, accounts, settings, IVR flows, queues, routing, ring groups, conferences (CRUD) | **Go API** | 3003 |
| Browser signalling: presence, conference rooms, queue dashboards | **Go API** (`/api/g/signal`) | 3003 |
| SIP registration, call routing, IVR runtime, queues, transfer, park, conferences, voicemail, PSTN | **Go engine** | 3006 · SIP via drachtio |
| Conference controls, TTS render, callbacks (internal, keyed) | **Go engine** `/internal/*` | 3006 |
| Developer API keys, click-to-call widget | **Go API** | 3003 |
| Web UI (PWA) | **Next.js** | 4500 |

## Tech Stack

- **Go API + engine** (`server/`) — Go, gin, gorm, go-redis, golang-jwt; own drachtio and FreeSWITCH (ESL) clients in `server/pkg`
- **Web** (`web/`) — Next.js 15, React 19, SIP.js, Zustand, Tailwind, shadcn/ui
- **Mobile** (`mobile/`) — Flutter (Dart), `sip_ua` (SIP-over-WS) + `flutter_webrtc`, CallKit / ConnectionService, Firebase push
- **Widget** (`packages/voice-widget/`) — `@enjoys/voice-widget`, TypeScript, SIP.js, tsup (embeddable click-to-call bundle)
- **Infra** — Postgres, Valkey, Drachtio, FreeSWITCH (via Docker)
- **Legacy** (`src/`) — the frozen Bun/TypeScript engine

> The API speaks one JSON envelope — `{ success, message, data }`
> (`server/internal/response`).

## Ports

> Host ports for the datastores are **shifted** (5432 / 6379 were already in use on
> the host) and bound to **loopback only**. Containers still use the standard ports
> internally; only the host-published port differs.

### Application services

| Port | Service | Env var | Proto | Notes |
|------|---------|---------|-------|-------|
| 4500 | Web UI (Next.js) | `next -p 4500` | TCP | `web/` frontend |
| 3003 | Go REST API + signalling socket | `PORT` | TCP/WS | host + container 3003 |
| 3006 | Go call engine HTTP (health, `/internal/*`) | `ENGINE_HTTP_ADDR` | TCP | |
| 8086 | Go engine outbound-ESL listener (FreeSWITCH connects) | `ENGINE_ESL_LISTEN_PORT` | TCP | media control |
| 3004 | Media-stream WS (AI agent audio) | `MEDIA_STREAM_WS_PORT` | TCP/WS | only with AI streaming on |

### Datastores (`docker/docker-compose.dev.yml`, loopback-only)

| Host port | Container port | Service | Env var |
|-----------|----------------|---------|---------|
| 5442 | 5432 | Postgres | `DATABASE_URL` |
| 6372 | 6379 | Valkey (no password, `127.0.0.1` only) | `VALKEY_ADDR` |

### SIP / media infrastructure (Docker containers)

| Port | Service | Env var | Proto |
|------|---------|---------|-------|
| 5060 | Drachtio SIP (trunk / external UAs) | `TRUNK_PORT` | UDP + TCP |
| 5065 | Drachtio SIP over WebSocket (browser SIP.js) | `SIP_WS_PORT` | TCP/WS |
| 5090 | FreeSWITCH MRF SIP profile (`drachtio_mrf`) | — | UDP + TCP |
| 8021 | FreeSWITCH ESL (Event Socket) | `FREESWITCH_PORT` | TCP |
| 9022 | Drachtio control socket | `DRACHTIO_PORT` | TCP |
| 22222 | RTPEngine control | `RTPENGINE_PORT` | UDP |
| 16384–16403 | FreeSWITCH RTP media | — | UDP |

## Quick Start (local dev)

> Tip: the interactive [`run.sh`](run.sh) helper wraps all of the Docker Compose
> commands below (pick env → action → service). Run `./run.sh` from the repo root.

### 1. Infrastructure (Postgres + Valkey)
```bash
cd docker
docker compose -f docker-compose.dev.yml up -d postgres valkey
```
Database migrations in `server/migrations/` are applied by the Go API on boot (they are
idempotent and also seed the test users below).

### 2. Go REST API (auth + data) — port 3003
```bash
cd server
go run .
```

### 3. Go call engine (telephony) — port 3006 + SIP via drachtio
```bash
cp .env.example .env    # edit with your settings (see SETUP.md)
cd server
go run ./cmd/engine
```
Needs drachtio and FreeSWITCH running (see **Docker** below).

### 4. Web UI — port 4500
```bash
cd web
bun install            # or: npm install
bun dev                # or: npm run dev
```

### 5. Make a test call
1. Open http://localhost:4500
2. Log in as `1001` / `password123`
3. In a second browser tab, log in as `1002` / `password123`
4. In **Contacts**, click the call button next to the other user
5. Accept the incoming call in the other tab — you now have a live WebRTC audio call

> Login is by **username (= extension)** + password. The same credentials work via
> `POST :3003/api/auth`.

## Test Users

Password for all three is `password123`; log in by **username (= extension)**. These
match the running dev database; the seed lives in
[server/migrations/001_initial.sql](server/migrations/001_initial.sql).

| Extension / Username | Name           | Mobile     |
|----------------------|----------------|------------|
| 1001                 | Alice Anderson | 9000000001 |
| 1002                 | Bob Brown      | 9000000002 |
| 1003                 | Carol Clark    | 9000000003 |

New accounts can be created via the signup screen or `POST :3003/api/auth/signup`
(the extension is derived from the mobile number).

## Selected API Endpoints

All under `:3003/api/g`. Admin-only routes are marked.

| Method | Path | Description |
|--------|------|-------------|
| POST   | `/auth` · `/auth/login` · `/auth/signup` · `/auth/refresh` | Log in / sign up / refresh (JWT pair + SIP config) |
| GET/PATCH | `/auth/me` | Session profile / rename |
| GET/POST/PUT/DELETE | `/ivr/flows` | IVR flow builder persistence |
| GET    | `/calls` · `/calls/:ext` | Call history (recents) |
| GET/POST | `/block/:ext` · `/forwarding/:ext` · `/follow-me/:ext` | Personal block list, forwarding, follow-me |
| GET    | `/voicemails/:ext` | Voicemails (+ `/:id/audio`) |
| CRUD   | `/queues` (admin) | Call queues, members, callbacks, stats |
| CRUD   | `/routing-rules` · `/ring-groups` (admin) · `/blocked-callers` (admin) | Routing |
| GET/POST | `/conferences/live` · `/conferences/live/:room/control` (admin) | Live rooms and controls |
| CRUD   | `/conferences/scheduled` · `/conferences/recordings` (admin) | Booked rooms, recordings |
| GET    | `/park` | Calls waiting in park slots |
| WS     | `/signal` | Presence, conference rooms, queue dashboards |

## Embed the click-to-call widget

Third-party sites add browser WebRTC calling with a single script tag. The bundle
auto-boots from its `data-enjoys-key` (a publishable `pk_…` key), validates the key
server-side, and only then renders — gated by the origins you allow for that key.

**From your own voice domain** — `apiBase` is auto-derived from the script's origin, so
nothing else is required:

```html
<script
  src="https://voice.yourdomain.com/widget.js"
  data-enjoys-key="pk_live_xxxxxxxx"
  defer
></script>
```

**From a public CDN** — the package is published as
[`@enjoys/voice-widget`](https://www.npmjs.com/package/@enjoys/voice-widget), so jsDelivr
and unpkg serve the bundle directly. You **must** add `data-api-base`, because the embed
otherwise derives the API origin from the script's origin (which would be the CDN):

```html
<script
  src="https://cdn.jsdelivr.net/npm/@enjoys/voice-widget@0.1.1/dist/widget.js"
  data-enjoys-key="pk_live_xxxxxxxx"
  data-api-base="https://voice.yourdomain.com"
  defer
></script>
```

Optional attributes: `data-position` (`bottom-right` | `bottom-left`), `data-accent`,
`data-label`, `data-title`, plus reaction GIFs `data-happy-gif` / `data-angry-gif`
(`data-gifs` off-toggle, `data-gif-blend` = `multiply` | `screen`). The server-to-server
secret (`sk_…`) must never appear in browser code. See
[packages/voice-widget/README.md](packages/voice-widget/README.md) for the npm /
programmatic API.

## Mobile app (Flutter softphone)

A native **iOS + Android** softphone lives in [mobile/](mobile/). It logs in against
the same Go API as the web dialer, registers as a SIP-over-WebSocket endpoint, makes
and receives WebRTC calls, and **rings on the lock screen / in the background** via
CallKit (iOS) + ConnectionService (Android), woken by push.

Everything is discovered at login — the app only needs the Go API base URL; the
login response carries the SIP config (`sipWsUrl`, `domain`) used to register.

```bash
cd mobile
flutter create --org com.enjoys --project-name enjoys_voice .   # generate android/ + ios/
flutter pub get
# merge native_setup/* into the generated projects, add Firebase config, then run:
flutter run \
  --dart-define=GO_API_BASE=http://<LAN_IP>:3003 \
  --dart-define=NODE_API_BASE=http://<LAN_IP>:3001 \
  --dart-define=SIP_WS_URL_OVERRIDE=ws://<LAN_IP>:5065 \
  --dart-define=SIP_DOMAIN_OVERRIDE=<LAN_IP>
```

Background incoming calls are opt-in on the backend (engine `PUSH_ENABLED=true`
+ `FCM_SERVICE_ACCOUNT_FILE`); with push disabled the app still works fully in the foreground.
See [mobile/README.md](mobile/README.md) for the full setup, native config, and
background-call flow.

## SIP Trunk (PSTN)

Outbound/inbound PSTN calls go through a SIP trunk (e.g. Twilio Elastic SIP Trunking).
Configure it via `TRUNK_*` environment variables (leave `TRUNK_HOST` empty to disable
and run internal-only):

```bash
TRUNK_HOST=yourtrunk.pstn.twilio.com
TRUNK_PORT=5060
TRUNK_TRANSPORT=udp
TRUNK_USERNAME=...
TRUNK_PASSWORD=...
TRUNK_CALLER_NUMBER=+15551234567
```

With no trunk configured the system runs in **internal-only mode** — calls between
registered users via WebRTC, no external dependency. See [SETUP.md](SETUP.md) for the
full trunk + FreeSWITCH walkthrough.

## Docker (full SIP stack)

```bash
cd docker
docker compose -f docker-compose.dev.yml up -d
```

Starts Drachtio, FreeSWITCH, Postgres and Valkey. The production stack and reverse-proxy
config live in [docker/docker-compose.prod.yml](docker/docker-compose.prod.yml) and
[prod/](prod/) (Caddy, coTURN). The interactive [`run.sh`](run.sh) helper can target
either environment.

> **Optional — `mod_audio_stream`.** A standalone, build-from-source FreeSWITCH image
> that bakes in [`mod_audio_stream`](https://github.com/amigniter/mod_audio_stream)
> (forks live call audio to a WebSocket for STT/AI gateways) **plus Piper neural TTS**
> (the same feature as the published `mullayam06/freeswitch-piper` image) lives in
> [docker/freeswitch-audiostream/](docker/freeswitch-audiostream/). It's separate
> because the module is compiled and the default media image is a minified rootfs
> with no toolchain.

## Learning the system

New to VoIP / SIP / WebRTC? See [LEARNING.md](LEARNING.md) — a ground-up guide (SIP, SDP,
RTP, STUN/TURN/ICE, PSTN trunks, B2BUA) mapped onto this codebase, with interview Q&A.

## Project Structure

```
server/      Go REST API (main.go) + call engine (cmd/engine), internal/, pkg/, migrations/
web/         Next.js web PWA           — app/ (softphone, control-plane/, ivr builder)
mobile/      Flutter softphone         — lib/, native_setup/, pubspec.yaml
packages/    Shared packages           — voice-widget (@enjoys/voice-widget)
docker/      Local infra + SIP stack   — compose files, FreeSWITCH images
prod/        Production deploy         — Caddy, coTURN, compose
src/         Frozen Bun/TS engine      — reference only
```

See [ARCHITECTURE.md](ARCHITECTURE.md) for call-flow diagrams and [SETUP.md](SETUP.md)
for production deployment. To stand up the AI voice agent, see
[AI_AGENT_SETUP.md](AI_AGENT_SETUP.md). The mobile softphone has its own
[mobile/README.md](mobile/README.md), and the embeddable click-to-call widget is
documented in [packages/voice-widget/README.md](packages/voice-widget/README.md).

## Features

- **Softphones** — browser PWA and native iOS/Android app (CallKit + push, lock-screen ringing); DTMF pad, mute, presence, recents
- **IVR flow builder** — visual canvas: menus, collect digits, conditions (caller ID, time, business hours, holidays), webhooks, email, voicemail, transfer to extensions / queues / phone numbers / mailboxes, conference join, meeting dial-in
- **Call queues (ACD)** — ring strategies, skills, hold music, position announcements, callbacks, overflow, agent pause, live dashboard
- **Routing** — rules with caller and time conditions, ring groups (simultaneous / sequential), follow-me, company block list, reject anonymous callers
- **Transfer** — SIP REFER blind and attended (Replaces), call park (dial 700 / 701–720) with pickup and timeout recall
- **Conferences** — PIN rooms, host controls (mute, deafen, remove, lock, record), dial-out to phone numbers, join/leave tones, name announcements, wait-for-host music, per-room caps, booked rooms, recordings
- **Voicemail** — capture, transcription, in-browser playback, missed-call / voicemail notifications (push + email)
- **Recording** — per-user call recording with playback
- **PSTN** — SIP trunk, verified caller ID, rate plans, prepaid balances with mid-call cutoff
- **Control Plane** — users, calls, queues, routing, conferences, rates, trunks, hours, API keys, webhooks, audit
- **Click-to-call widget** and developer API keys
- Basic AI voice agent (frozen) — see [AI_AGENT_SETUP.md](AI_AGENT_SETUP.md)

## Reference Links
- https://hub.docker.com/r/safarov/freeswitch/
- https://hub.docker.com/r/mlan/asterisk
- https://github.com/drachtio/docker-drachtio-freeswitch-mrf
- https://github.com/PatrickBaus/freeswitch-docker
- https://developer.signalwire.com/freeswitch/
- https://yate.ro/
- https://github.com/sems-server/sems
- https://github.com/open5gs