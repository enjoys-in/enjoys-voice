// Command spike is an end-to-end check of the Go call path against a real
// drachtio-server and FreeSWITCH: it answers every INVITE with media, plays a
// prompt, collects one DTMF digit, reads it back and hangs up.
//
// It reads the same environment variables as the Node.js engine:
//
//	DRACHTIO_HOST / DRACHTIO_PORT / DRACHTIO_SECRET
//	FREESWITCH_HOST / FREESWITCH_PORT / FREESWITCH_SECRET
//	FREESWITCH_LISTEN_ADDRESS / FREESWITCH_LISTEN_PORT  (address FreeSWITCH dials back to)
//	SOUNDS_PATH                                         (FreeSWITCH sounds root)
//
// drachtio-server spreads INVITEs across every connected application, so stop
// the Node.js engine (or route by tag) while running this.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/enjoys-in/enjoys-voice/packages/voice-engine/drachtio"
	"github.com/enjoys-in/enjoys-voice/packages/voice-engine/mrf"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug}))
	if err := run(log); err != nil {
		log.Error("spike failed", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srf := drachtio.New(drachtio.Config{
		Address: net.JoinHostPort(env("DRACHTIO_HOST", "127.0.0.1"), env("DRACHTIO_PORT", "9022")),
		Secret:  env("DRACHTIO_SECRET", "siprocks"),
		Logger:  log,
	})
	defer srf.Close()

	listenPort := env("FREESWITCH_LISTEN_PORT", "8085")
	// Set once the media server is up; INVITEs before that get 503.
	var media atomic.Pointer[mrf.MediaServer]
	srf.Handle("INVITE", func(req *drachtio.Request, res *drachtio.Response) {
		ms := media.Load()
		if ms == nil || !ms.Connected() {
			_ = res.Send(503, "", nil)
			return
		}
		handleCall(ctx, log, ms, req)
	})

	if err := srf.Connect(ctx); err != nil {
		return err
	}
	ms, err := mrf.Connect(ctx, srf, mrf.Config{
		Address:           net.JoinHostPort(env("FREESWITCH_HOST", "127.0.0.1"), env("FREESWITCH_PORT", "8021")),
		Secret:            env("FREESWITCH_SECRET", "JambonzR0ck$"),
		ListenAddress:     ":" + listenPort,
		AdvertisedAddress: net.JoinHostPort(env("FREESWITCH_LISTEN_ADDRESS", "host.docker.internal"), listenPort),
		Logger:            log,
	})
	if err != nil {
		return err
	}
	defer ms.Close()
	media.Store(ms)

	log.Info("spike ready: call any number routed to drachtio", "freeswitch_sip", ms.SIP().IPv4UDP)
	<-ctx.Done()
	return nil
}

// handleCall: answer with media, prompt, collect one digit, say it, hang up.
func handleCall(ctx context.Context, log *slog.Logger, ms *mrf.MediaServer, req *drachtio.Request) {
	// Absolute paths, as the Node engine uses (SOUNDS_PATH).
	voice := env("SOUNDS_PATH", "/usr/share/freeswitch/sounds") + "/en/us/callie"
	log = log.With("call_id", req.CallID().Value(), "from", req.CallingNumber())
	callCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	ep, dlg, err := ms.ConnectCaller(callCtx, req, mrf.ConnectOptions{})
	if err != nil {
		log.Error("connect caller failed", "err", err)
		// The caller must always get a final response. A failure from the
		// media server (e.g. 488, no RTP ports) is not the caller's fault: 480.
		if !req.Res.Finished() {
			status := 480
			var se *drachtio.SipError
			if errors.As(err, &se) && se.Status == 487 {
				status = 487 // caller cancelled
			}
			_ = req.Res.Send(status, "", nil)
		}
		return
	}
	log.Info("call connected", "channel", ep.UUID)

	// Caller hangs up -> release the media endpoint.
	dlg.OnDestroy(func(*drachtio.Request, string) {
		cancel()
		releaseCtx, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		_ = ep.Destroy(releaseCtx)
	})

	res, err := ep.PlayCollect(callCtx, mrf.CollectOptions{
		File:    voice + "/ivr/8000/ivr-please_enter_extension_followed_by_pound.wav",
		Max:     1,
		Timeout: 10 * time.Second,
	})
	switch {
	case err != nil:
		log.Warn("collect failed", "err", err)
	case res.Digits != "":
		log.Info("caller pressed", "digit", res.Digits)
		if _, err := ep.PlayFile(callCtx, voice+"/digits/8000/"+res.Digits+".wav"); err != nil {
			log.Warn("playback failed", "err", err)
		}
	default:
		log.Info("no digit entered")
	}

	hangupCtx, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	if err := dlg.Destroy(hangupCtx, nil); err != nil {
		log.Warn("hangup failed", "err", err)
	}
	if err := ep.Destroy(hangupCtx); err != nil {
		log.Warn("endpoint release failed", "err", err)
	}
	log.Info("call finished")
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
