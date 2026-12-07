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
	out := a.resample(8000)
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
	d := &Deepgram{key: "dg", voice: "aura-2-orion-en", url: u, rate: 8000, client: http.DefaultClient}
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
	s := &Sarvam{key: "sv", voice: "anushka", language: "hi", url: u, rate: 8000, client: http.DefaultClient}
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
	s := &Speechmatics{key: "sm", voice: "theo", url: u + "/generate", src: 16000, rate: 8000, client: http.DefaultClient}
	pcm, err := s.Synthesize(context.Background(), "Hi")
	if err != nil || len(pcm) != 1600 {
		t.Fatalf("raw 16 kHz PCM must be resampled: %d %v", len(pcm), err)
	}
	if g.header.Get("Authorization") != "Bearer sm" || g.path != "/generate/theo" || g.body["text"] != "Hi" {
		t.Fatalf("%v %s %v", g.header, g.path, g.body)
	}
}

func TestNew(t *testing.T) {
	if _, err := New("sarvam", "", "en", Config{}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("%v", err)
	}
	if _, err := New("polly", "", "en", Config{}); !errors.Is(err, ErrUnknownProvider) {
		t.Fatalf("unknown provider: %v", err)
	}
	if s, err := New("", "", "", Config{DeepgramKey: "k"}); err != nil || s.(*Deepgram).rate != SampleRate {
		t.Fatalf("an empty provider is deepgram at 8 kHz: %v", err)
	}
	s, err := New("cartesia", "", "", Config{CartesiaKey: "k", Rate: 16000})
	if c, _ := s.(*Cartesia); err != nil || c.rate != 16000 || c.voice != cartesiaVoice || c.model != cartesiaModel || c.version != cartesiaVersion {
		t.Fatalf("cartesia defaults: %+v %v", s, err)
	}
	for _, p := range Providers {
		if _, ok := registry[p]; !ok {
			t.Errorf("%s is listed but not registered", p)
		}
	}
}

func TestWAVRoundTrip(t *testing.T) {
	a, err := parseWAV(WAV(make([]byte, 640), 16000))
	if err != nil || a.rate != 16000 || a.channels != 1 || len(a.data) != 640 {
		t.Fatalf("%+v %v", a, err)
	}
}

func TestKokoro(t *testing.T) {
	u, g := service(t, wav(24000, 1, 2400))
	k := newKokoro("", "", Config{KokoroURL: u + "/", Rate: 16000}).(*Kokoro)
	pcm, err := k.Synthesize(context.Background(), "Welcome")
	if err != nil || len(pcm) != 1600*2 {
		t.Fatalf("24 kHz, 0.1 s, must become 1600 samples at 16 kHz: %d %v", len(pcm)/2, err)
	}
	if g.path != "/v1/audio/speech" || g.body["voice"] != "af_heart" || g.body["model"] != "kokoro" ||
		g.body["input"] != "Welcome" || g.body["response_format"] != "wav" || g.body["stream"] != false {
		t.Fatalf("%s %v", g.path, g.body)
	}
}

func TestCartesia(t *testing.T) {
	u, g := service(t, make([]byte, 1601))
	c := &Cartesia{key: "ck", version: "2026-08-14", model: "sonic-3.6", voice: "v1", language: "en-US", url: u, rate: 8000, client: http.DefaultClient}
	pcm, err := c.Synthesize(context.Background(), "Hello")
	if err != nil || len(pcm) != 1600 {
		t.Fatalf("%d %v", len(pcm), err)
	}
	if g.header.Get("X-API-Key") != "ck" || g.header.Get("Cartesia-Version") != "2026-08-14" {
		t.Fatalf("headers %v", g.header)
	}
	format := g.body["output_format"].(map[string]any)
	voice := g.body["voice"].(map[string]any)
	if g.body["model_id"] != "sonic-3.6" || g.body["transcript"] != "Hello" || g.body["language"] != "en" || voice["id"] != "v1" ||
		format["container"] != "raw" || format["encoding"] != "pcm_s16le" || format["sample_rate"] != float64(8000) {
		t.Fatalf("body %v", g.body)
	}
}

func TestVoices(t *testing.T) {
	ctx := context.Background()
	old, _ := service(t, []byte(`{"voices":["af_heart","bm_george"]}`))
	got, err := listKokoro(ctx, http.DefaultClient, old)
	if err != nil || len(got) != 2 || got[1] != (Voice{ID: "bm_george", Name: "George", Language: "en-GB", Gender: "male"}) {
		t.Fatalf("names: %+v %v", got, err)
	}
	newer, _ := service(t, []byte(`{"voices":[{"id":"af_heart","name":"af_heart"}],"default_voice":"af_heart"}`))
	if got, err := listKokoro(ctx, http.DefaultClient, newer); err != nil || len(got) != 1 || got[0].Name != "Heart" || got[0].Gender != "female" {
		t.Fatalf("objects: %+v %v", got, err)
	}

	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		if r.URL.Query().Get("starting_after") == "" {
			_, _ = w.Write([]byte(`{"data":[{"id":"a","name":"Skylar","language":"en","gender":"feminine","status":"active"},{"id":"x","status":"archived"}],"has_more":true,"next_page":"x"}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"b","name":"Daniel","gender":"masculine"}],"has_more":false,"next_page":null}`))
	}))
	defer srv.Close()
	got, err = listCartesia(ctx, http.DefaultClient, srv.URL, cartesiaHeader("k", "v"))
	if err != nil || len(got) != 2 || got[0] != (Voice{ID: "a", Name: "Skylar", Language: "en", Gender: "female"}) || got[1].Gender != "male" {
		t.Fatalf("cartesia: %+v %v", got, err)
	}
	if len(queries) != 2 || queries[1] != "limit=100&starting_after=x" {
		t.Fatalf("pages %v", queries)
	}

	if got, err := Voices(ctx, "speechmatics", Config{SpeechmaticsKey: "k"}); err != nil || len(got) == 0 {
		t.Fatalf("curated: %v", err)
	}
	if _, err := Voices(ctx, "cartesia", Config{}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("unconfigured: %v", err)
	}
}
