package drachtio

import (
	"io"
	"log/slog"
	"runtime"
	"strconv"
	"testing"

	"github.com/emiago/sipgo/sip"
)

// TestIdleDialogFootprint checks that an established, idle dialog holds no
// goroutine, and reports its approximate heap cost.
func TestIdleDialogFootprint(t *testing.T) {
	const n = 10_000
	c := New(Config{Address: "127.0.0.1:0", Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})

	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	goroutines := runtime.NumGoroutine()

	local := Session{URI: "sip:10.0.0.1:5060", SDP: "v=0\r\n", Contact: "<sip:10.0.0.1:5060>"}
	remote := Session{URI: "sip:alice@10.0.0.9:5060", SDP: "v=0\r\n"}
	dialogs := make([]*Dialog, n)
	for i := range dialogs {
		id := "dlg-" + strconv.Itoa(i)
		d := newDialog(c, nil, DialogUAS, sip.INVITE, id, "call-"+strconv.Itoa(i), "lt", "rt", local, remote, nil)
		d.start(func(d *Dialog) { d.OnDestroy(func(*Request, string) {}) })
		dialogs[i] = d
	}

	runtime.GC()
	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	if g := runtime.NumGoroutine(); g > goroutines {
		t.Fatalf("idle dialogs hold goroutines: %d before, %d after", goroutines, g)
	}
	perDialog := (after.HeapAlloc - before.HeapAlloc) / n
	t.Logf("idle dialog: ~%d bytes of heap, 0 goroutines (%d dialogs)", perDialog, n)
	if perDialog > 4096 {
		t.Errorf("idle dialog uses %d bytes; expected well under 4 KiB", perDialog)
	}
	runtime.KeepAlive(dialogs)
}
