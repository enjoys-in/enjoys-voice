package tts

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// wav builds a 16-bit WAV of n frames, with a LIST chunk of odd size before
// the data.
func wav(rate, channels, n int) []byte {
	data := make([]byte, n*channels*2)
	for i := range n * channels {
		binary.LittleEndian.PutUint16(data[i*2:], uint16(int16(1000)))
	}
	var b []byte
	put := func(s string) { b = append(b, s...) }
	u32 := func(v int) { b = binary.LittleEndian.AppendUint32(b, uint32(v)) }
	u16 := func(v int) { b = binary.LittleEndian.AppendUint16(b, uint16(v)) }
	put("RIFF")
	u32(0)
	put("WAVE")
	put("LIST")
	u32(3)
	b = append(b, 'a', 'b', 'c', 0)
	put("fmt ")
	u32(16)
	u16(1)
	u16(channels)
	u32(rate)
	u32(rate * channels * 2)
	u16(channels * 2)
	u16(16)
	put("data")
	u32(len(data))
	return append(b, data...)
}

func TestWAV(t *testing.T) {
	a, err := parseWAV(wav(16000, 2, 1600))
	if err != nil || a.rate != 16000 || a.channels != 2 {
		t.Fatalf("%+v %v", a, err)
	}
	out := a.to8k()
	if len(out) != 800*2 {
		t.Fatalf("16 kHz stereo, 0.1 s, must become 800 samples at 8 kHz: %d", len(out)/2)
	}
	if v := int16(binary.LittleEndian.Uint16(out[100:])); v != 1000 {
		t.Fatalf("level %d", v)
	}
	if _, err := parseWAV([]byte("RIFF....WAVEjunk")); err == nil {
		t.Fatal("no data chunk")
	}
}

type got struct {
	path, query string
	header      http.Header
	body        map[string]any
}

func service(t *testing.T, reply []byte) (string, *got) {
	g := &got{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &g.body)
		g.path, g.query, g.header = r.URL.Path, r.URL.RawQuery, r.Header.Clone()
		_, _ = w.Write(reply)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, g
}

func TestDeepgram(t *testing.T) {
	u, g := service(t, make([]byte, 1601))
	d := &Deepgram{key: "dg", voice: "aura-2-orion-en", url: u, client: http.DefaultClient}
	pcm, err := d.Synthesize(context.Background(), "Hello")
	if err != nil || len(pcm) != 1600 {
		t.Fatalf("%d %v", len(pcm), err)
	}
	for _, p := range []string{"model=aura-2-orion-en", "encoding=linear16", "sample_rate=8000", "container=none"} {
		if !strings.Contains(g.query, p) {
			t.Errorf("query %s lacks %s", g.query, p)
		}
	}
	if g.header.Get("Authorization") != "Token dg" || g.body["text"] != "Hello" {
		t.Fatalf("%v %v", g.header, g.body)
	}
}

func TestSarvam(t *testing.T) {
	reply, _ := json.Marshal(map[string]any{"audios": []string{base64.StdEncoding.EncodeToString(wav(8000, 1, 400))}})
	u, g := service(t, reply)
	s := &Sarvam{key: "sv", voice: "anushka", language: "hi", url: u, client: http.DefaultClient}
	pcm, err := s.Synthesize(context.Background(), "Namaste")
	if err != nil || len(pcm) != 800 {
		t.Fatalf("%d %v", len(pcm), err)
	}
	if g.header.Get("api-subscription-key") != "sv" || g.body["target_language_code"] != "hi-IN" || g.body["speaker"] != "anushka" || g.body["speech_sample_rate"] != float64(8000) {
		t.Fatalf("%v %v", g.header, g.body)
	}
}

func TestSpeechmaticsRawPCM(t *testing.T) {
	u, g := service(t, make([]byte, 3200))
	s := &Speechmatics{key: "sm", url: u, rate: 16000, client: http.DefaultClient}
	pcm, err := s.Synthesize(context.Background(), "Hi")
	if err != nil || len(pcm) != 1600 {
		t.Fatalf("raw 16 kHz PCM must be resampled: %d %v", len(pcm), err)
	}
	if g.header.Get("Authorization") != "Bearer sm" {
		t.Fatal("auth")
	}
}

func TestNew(t *testing.T) {
	if _, err := New("sarvam", "", "en", Config{}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("%v", err)
	}
	if _, err := New("polly", "", "en", Config{}); err == nil {
		t.Fatal("unknown provider")
	}
}
