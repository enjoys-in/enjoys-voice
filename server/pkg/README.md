# Go call-path libraries (`server/pkg`)

Go replacements for the Node.js call-path libraries, used by the Go call engine
(`server/cmd/engine`). They live in the `server` module so the engine can share
the API's models and repositories; the API binary does not import them.

| Go package | Replaces (Node) | What it does |
|---|---|---|
| `drachtio` | `drachtio-srf` | Client for drachtio-server's TCP control protocol (TCP or TLS; outbound or listen mode): routing, responses, out-of-dialog requests, stateful proxying, INVITE and SUBSCRIBE dialogs (UAS / UAC / B2BUA), digest auth, CANCEL, PRACK, CDRs |
| `esl` | `drachtio-modesl` | FreeSWITCH Event Socket: inbound (we dial `:8021`) and outbound (`socket` app dials us) |
| `mrf` | `drachtio-fsmrf` | Media on FreeSWITCH: `ConnectCaller`, `CreateEndpoint`, play / say / speak / collect / record / bridge, conferences (`CreateConference`, member operations), mute / gain / dub, audio fork, transcription, VAD |
| `sdp` | `sdp-transform` (subset) | Offer/answer helpers: origin, direction (hold, 3pcc), codec preference, SRTP detection |
| `internal/serial`, `internal/uid` | — | Ordered task queue with no idle goroutine; UUIDs |
| `../cmd/spike` | — | End-to-end check: answer → prompt → collect a digit → hang up |

SIP messages are modelled with [`github.com/emiago/sipgo/sip`](https://github.com/emiago/sipgo)
(parsing/serialisation only — drachtio-server owns transport and transactions).
Digest auth uses [`github.com/icholy/digest`](https://github.com/icholy/digest) (RFC 7616: MD5, SHA-256).

## How a call flows

```
caller ──SIP──▶ drachtio-server ◀──TCP :9022──▶ drachtio.Client
                     │                              │ mrf.ConnectCaller
                     │ INVITE  User-Agent: drachtio-fsmrf:<id>
                     ▼         X-esl-outbound: <host:port>
                FreeSWITCH ──dialplan `socket … async full`──▶ esl.Server ─▶ mrf.Endpoint
                     ▲                                                     (matched by <id>)
caller ◀════════ RTP ════════▶ FreeSWITCH            Endpoint.Play / PlayCollect / Bridge …
```

## Standards

- RFC 3261 SIP: 405 + `Allow` for unhandled methods, 481 for unknown dialogs,
  487 on CANCEL, 491 on re-INVITE glare, ACK/BYE for a 2xx that crosses our CANCEL,
  CSeq + 1 with the same Call-ID / From tag on digest retry, Timer B/H bounds
- RFC 3262 reliable provisionals: PRACK with `RAck`, 2xx held until PRACKed (B2BUA)
- RFC 3264 offer/answer: hold = `a=sendonly` per stream, 3pcc via `CreateUACOffer`
- RFC 3311 UPDATE in early dialogs, RFC 3326 `Reason` forwarded on CANCEL
- RFC 7616 / RFC 8760 digest: strongest offered algorithm, `qop=auth`
- RFC 6665 subscriptions, tracked per Event package + id; a subscriber ends one
  with `SUBSCRIBE Expires: 0`, a notifier with a final `NOTIFY` (terminated)
- RFC 4568: the 3pcc "black hole" answer declines SDES keys on RTP/AVP instead
  of echoing the offerer's key (FreeSWITCH rejects the echo)

Where drachtio-srf deviates from the RFCs this port follows the RFC and says so
in the code (e.g. unhandled out-of-dialog requests get 405 rather than 404;
an unmatched PRACK gets 481).

## Concurrency and memory

- **One** TCP connection to drachtio-server carries every call.
- An idle call holds **no goroutine**: dialog and endpoint events run on
  `internal/serial` queues whose worker exists only while work is pending.
  Measured ≈ 600 bytes of heap per idle dialog (`TestIdleDialogFootprint`).
- Each FreeSWITCH channel connection has exactly one reader goroutine and a
  4 KiB read buffer; events go to callbacks, not per-event channels.
- Incoming requests are handled on their own goroutine; responses for a
  request we sent are delivered through an unbounded per-request queue, so the
  reader never blocks.
- Dialog reservations: a 2xx registers its dialog id on the reader goroutine,
  so an ACK/BYE that races ahead of `Dialog` creation is buffered, not rejected.

## Usage sketch

```go
srf := drachtio.New(drachtio.Config{Address: "127.0.0.1:9022", Secret: "siprocks"})
ms := ... // mrf.Connect(ctx, srf, mrf.Config{Address: "127.0.0.1:8021", ListenAddress: ":8085", AdvertisedAddress: "host.docker.internal:8085"})

srf.Handle("INVITE", func(req *drachtio.Request, res *drachtio.Response) {
    ep, dlg, err := ms.ConnectCaller(ctx, req, mrf.ConnectOptions{})
    if err != nil { return }
    dlg.OnDestroy(func(*drachtio.Request, string) { ep.Destroy(context.Background()) })
    ep.PlayFile(ctx, "ivr/welcome.wav")
})
_ = srf.Connect(ctx)
```

## Run

```bash
cd server
go test ./pkg/... ./internal/serial/...   # unit tests (fake drachtio-server / FreeSWITCH)
go run ./cmd/spike                         # against the docker stack; stop the Node engine first
```

`go test -race` needs cgo (a C compiler); run it on Linux/CI.

## Differences from the Node packages

Behaviour follows the RFCs where drachtio-srf / drachtio-fsmrf do not:

- Unhandled out-of-dialog requests get 405 + `Allow` (srf: 404); unknown
  in-dialog requests 481; an unmatched PRACK 481.
- Hold offers `a=sendonly` per stream (srf: `a=inactive`).
- SUBSCRIBE dialogs end correctly on the subscriber side (srf keyed
  subscriptions by URI, so a subscriber dialog never ended).
- `Endpoint.Destroy` uses `uuid_kill`; fsmrf's queued `hangup` application
  never runs while another application (e.g. `conference`) is active.
- Bugs not carried over: fsmrf `confPlay` volume option and duplicated
  `forkAudioStop` metadata; srf proxy response grouping.

## Verified against the dev stack

Answering calls, prompts, DTMF, hang-up during a prompt, reconnecting after a
drachtio restart, concurrent calls, conferences (create, size, lock, record,
play, destroy), say, mute, `record_session`.

Not verifiable there: WebRTC/SRTP calls (needs a browser), CANCEL while
ringing (the spike answers too fast), and the jambonz media modules —
`mod_audio_fork`, `mod_dub`, `mod_vad_detect`, `*_transcribe` are not in the
dev FreeSWITCH image (the calls return FreeSWITCH's `-ERR … not found`).
