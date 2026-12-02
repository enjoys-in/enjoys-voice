package teams

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dialplan"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dispatch"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/ivr"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
)

type media struct{ dialIn, conf string }

func (m *media) JoinTeams(_ context.Context, _ ivr.Call, dialIn, conf string, _ *drachtio.Request, _ *drachtio.Response) bool {
	m.dialIn, m.conf = dialIn, conf
	return true
}

type calls map[string]string

func (c calls) Retarget(_ context.Context, id, to string) error { c["to"] = to; return nil }
func (c calls) End(_ context.Context, id, s string, _ time.Time) error {
	c["status"] = s
	return nil
}

func TestJoin(t *testing.T) {
	m, c := &media{}, calls{}
	r := &Route{Media: m, TrunkEnabled: true, DefaultDialIn: "+18005550000", Calls: c, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	var u sip.Uri
	_ = sip.ParseUri("sip:teams@voice.test", &u)
	req := &drachtio.Request{Request: sip.NewRequest(sip.INVITE, u)}
	req.AppendHeader(sip.NewHeader(DialInHeader, "+442071234567"))
	call := &dispatch.Call{ID: "c1", Caller: "1001", Route: dialplan.Route{Type: dialplan.Teams, Target: "123456789"}}
	r.Handle(context.Background(), call, req, nil)
	if m.dialIn != "+442071234567" || m.conf != "123456789" || c["to"] != "teams:123456789" || c["status"] != "ended" {
		t.Fatalf("media %+v calls %v", m, c)
	}
}

func TestRateLimit(t *testing.T) {
	r := &Route{}
	for i := range attemptLimit {
		if !r.allow("1001") {
			t.Fatalf("attempt %d refused", i+1)
		}
	}
	if r.allow("1001") {
		t.Fatal("limit not enforced")
	}
	if !r.allow("1002") {
		t.Fatal("limit leaked to another caller")
	}
}
