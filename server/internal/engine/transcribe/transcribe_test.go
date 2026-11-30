package transcribe

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/events"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
)

func TestWhisperUploadsTheRecording(t *testing.T) {
	dir := t.TempDir()
	wav := filepath.Join(dir, "vm_1.wav")
	if err := os.WriteFile(wav, []byte("RIFF-fake-audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	installs := 0
	var fields map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/v1/models/Systran/faster-whisper-small":
			installs++
			w.WriteHeader(http.StatusCreated)
		case "/v1/audio/transcriptions":
			_, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			mr := multipart.NewReader(r.Body, params["boundary"])
			fields = map[string]string{}
			for {
				p, err := mr.NextPart()
				if err != nil {
					break
				}
				b, _ := io.ReadAll(p)
				fields[p.FormName()] = string(b)
				if p.FormName() == "file" {
					fields["filename"] = p.FileName()
					fields["type"] = p.Header.Get("Content-Type")
				}
			}
			_, _ = io.WriteString(w, `{"text":"  Hi, call me back.  "}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	wh := NewWhisper(srv.URL, "Systran/faster-whisper-small", "en", srv.Client())
	for range 2 {
		text, err := wh.Transcribe(context.Background(), wav)
		if err != nil || text != "Hi, call me back." {
			t.Fatalf("%q %v", text, err)
		}
	}
	if installs != 1 {
		t.Fatalf("model installed %d times", installs)
	}
	want := map[string]string{"file": "RIFF-fake-audio", "filename": "vm_1.wav", "type": "audio/wav",
		"model": "Systran/faster-whisper-small", "response_format": "json", "language": "en"}
	for k, v := range want {
		if fields[k] != v {
			t.Errorf("%s = %q, want %q", k, fields[k], v)
		}
	}
}

func TestWhisperReportsServerErrors(t *testing.T) {
	wav := filepath.Join(t.TempDir(), "a.wav")
	_ = os.WriteFile(wav, []byte("x"), 0o644)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/models/") {
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, "model crashed")
	}))
	defer srv.Close()
	_, err := NewWhisper(srv.URL, "m", "", srv.Client()).Transcribe(context.Background(), wav)
	if err == nil || !strings.Contains(err.Error(), "500") || !strings.Contains(err.Error(), "model crashed") {
		t.Fatalf("err %v", err)
	}
}

type vm struct {
	mailbox, file, status, text string
}

type fakeStore struct {
	mu  sync.Mutex
	vms map[int64]*vm
}

func (f *fakeStore) PendingTranscripts(context.Context, int) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ids []int64
	for id, v := range f.vms {
		if v.status == store.TranscriptPending {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (f *fakeStore) PendingTranscript(_ context.Context, id int64) (string, string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.vms[id]
	if !ok || v.status != store.TranscriptPending {
		return "", "", false, nil
	}
	return v.mailbox, v.file, true, nil
}

func (f *fakeStore) SetTranscript(_ context.Context, id int64, status, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.vms[id].status, f.vms[id].text = status, text
	return nil
}

func (f *fakeStore) get(id int64) vm {
	f.mu.Lock()
	defer f.mu.Unlock()
	return *f.vms[id]
}

type locks struct {
	mu   sync.Mutex
	held map[string]int64
}

func (l *locks) IncrBy(_ context.Context, key string, delta int64, _ time.Duration) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.held[key] += delta
	return l.held[key], nil
}

func (l *locks) Del(_ context.Context, keys ...string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		delete(l.held, k)
	}
	return nil
}

type notifier struct {
	mu   sync.Mutex
	sent []string
}

func (n *notifier) Notify(ext, event string, data events.Data) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.sent = append(n.sent, ext+" "+event+" "+data["id"].(string))
}

type asr struct {
	files []string
	err   error
}

func (a *asr) Transcribe(_ context.Context, file string) (string, error) {
	a.files = append(a.files, file)
	return "hello there", a.err
}

func TestProcess(t *testing.T) {
	st := &fakeStore{vms: map[int64]*vm{
		1: {mailbox: "1002", file: "1002/20261130/vm_1.wav", status: store.TranscriptPending},
		2: {mailbox: "1002", file: "1002/20261130/vm_2.wav", status: store.TranscriptPending},
		3: {mailbox: "1002", file: "vm_3.wav", status: store.TranscriptDone, text: "old"},
		4: {mailbox: "1003", file: "vm_4.wav", status: store.TranscriptPending},
	}}
	lk := &locks{held: map[string]int64{"voicemail:transcribing:4": 1}}
	ev := &notifier{}
	rec := &asr{}
	tr := newTranscriber(Config{HostDir: "/data/voicemail", Timeout: time.Second}, rec, st, lk, ev, slog.New(slog.NewTextHandler(io.Discard, nil)))

	tr.process(1)
	if v := st.get(1); v.status != store.TranscriptDone || v.text != "hello there" {
		t.Fatalf("vm 1 %+v", v)
	}
	if rec.files[0] != filepath.Join("/data/voicemail", "1002", "20261130", "vm_1.wav") {
		t.Fatalf("file %s", rec.files[0])
	}
	if len(ev.sent) != 1 || ev.sent[0] != "1002 voicemail_transcribed 1" {
		t.Fatalf("notified %v", ev.sent)
	}
	if len(lk.held) != 1 {
		t.Fatalf("the lock must be released: %v", lk.held)
	}

	tr.process(3)
	tr.process(4)
	if len(rec.files) != 1 {
		t.Fatal("a done voicemail, or one another engine holds, must not be transcribed")
	}

	rec.err = errors.New("whisper down")
	tr.process(2)
	if v := st.get(2); v.status != store.TranscriptFailed || v.text != "" {
		t.Fatalf("vm 2 %+v", v)
	}
	if len(ev.sent) != 1 {
		t.Fatal("a failed transcript is not announced")
	}
}

func TestSweepQueuesPending(t *testing.T) {
	st := &fakeStore{vms: map[int64]*vm{
		7: {status: store.TranscriptPending},
		8: {status: store.TranscriptDone},
	}}
	tr := newTranscriber(Config{}, &asr{}, st, &locks{held: map[string]int64{}}, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	tr.sweep()
	if len(tr.queue) != 1 || <-tr.queue != 7 {
		t.Fatal("only pending voicemails are queued")
	}
}

func TestDisabledWithoutURL(t *testing.T) {
	if New(Config{}, nil, nil, nil, slog.Default()) != nil {
		t.Fatal("no URL, no transcriber")
	}
}
