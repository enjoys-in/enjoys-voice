package mediastream

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestMulaw(t *testing.T) {
	for b := range 256 {
		if b == 0x7f {
			continue
		}
		pcm := MulawToPCM([]byte{byte(b)})
		if got := PCMToMulaw(pcm)[0]; got != byte(b) {
			t.Fatalf("mu-law %#x -> %d -> %#x", b, int16(binary.LittleEndian.Uint16(pcm)), got)
		}
	}
	pcm := make([]byte, 2)
	for _, c := range []struct {
		sample int16
		mulaw  byte
	}{{0, 0xff}, {-1, 0x7f}, {32767, 0x80}, {-32768, 0x00}, {1000, 0xce}} {
		binary.LittleEndian.PutUint16(pcm, uint16(c.sample))
		if got := PCMToMulaw(pcm)[0]; got != c.mulaw {
			t.Errorf("encode %d = %#x, want %#x", c.sample, got, c.mulaw)
		}
	}
	if len(PCMToMulaw([]byte{1, 2, 3})) != 1 {
		t.Fatal("a trailing odd byte is ignored")
	}
}

// player opens streams and plays a greeting back on each.
type player struct {
	mu     sync.Mutex
	stream Stream
	frames [][]byte
	done   chan struct{}
}

func (p *player) Open(_ context.Context, s Stream) (Consumer, error) {
	p.mu.Lock()
	p.stream = s
	p.mu.Unlock()
	_ = s.Out.Play(make([]byte, 320))
	_ = s.Out.Clear()
	return p, nil
}

func (p *player) Audio(pcm []byte) {
	p.mu.Lock()
	p.frames = append(p.frames, pcm)
	p.mu.Unlock()
}

func (p *player) Close() { close(p.done) }

func readJSON(t *testing.T, c *websocket.Conn) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

func send(t *testing.T, c *websocket.Conn, v any) {
	t.Helper()
	b, _ := json.Marshal(v)
	if err := c.Write(context.Background(), websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
}

var silence = base64.StdEncoding.EncodeToString([]byte{0xff, 0xff, 0xff, 0xff})

func TestTwilioStream(t *testing.T) {
	p := &player{done: make(chan struct{})}
	base := serve(t, &Server{Token: "s3cret", Handlers: map[string]Handler{"bridge": p}, Provider: Twilio, Log: quiet()})
	c, _, err := websocket.Dial(context.Background(), base+"/media", nil)
	if err != nil {
		t.Fatal(err)
	}
	send(t, c, map[string]any{"event": "connected", "protocol": "Call"})
	send(t, c, map[string]any{"event": "start", "streamSid": "MZ1", "start": map[string]any{
		"streamSid": "MZ1", "callSid": "CA1",
		"customParameters": map[string]string{"mode": "bridge", "bridgeId": "1001", "token": "s3cret"},
	}})
	play := readJSON(t, c)
	if play["event"] != "media" || play["streamSid"] != "MZ1" {
		t.Fatalf("play %v", play)
	}
	if payload, _ := base64.StdEncoding.DecodeString(play["media"].(map[string]any)["payload"].(string)); len(payload) != 160 {
		t.Fatalf("320 bytes of PCM must go out as 160 bytes of mu-law, got %d", len(payload))
	}
	if clr := readJSON(t, c); clr["event"] != "clear" || clr["streamSid"] != "MZ1" {
		t.Fatalf("clear %v", clr)
	}
	send(t, c, map[string]any{"event": "media", "media": map[string]string{"payload": silence}})
	send(t, c, map[string]any{"event": "stop"})
	<-p.done
	if len(p.frames) != 1 || len(p.frames[0]) != 8 {
		t.Fatalf("frames %v", p.frames)
	}
	if s := p.stream; s.Provider != Twilio || s.UUID != "MZ1" || s.CallID != "CA1" || s.Params.Get("bridgeId") != "1001" {
		t.Fatalf("stream %+v", s)
	}
}

func TestTwilioStreamNeedsToken(t *testing.T) {
	p := &player{done: make(chan struct{})}
	base := serve(t, &Server{Token: "s3cret", Handlers: map[string]Handler{"bridge": p}, Provider: Twilio, Log: quiet()})
	c, _, _ := websocket.Dial(context.Background(), base+"/media", nil)
	send(t, c, map[string]any{"event": "start", "start": map[string]any{"streamSid": "MZ2",
		"customParameters": map[string]string{"mode": "bridge", "token": "guess"}}})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, _, err := c.Read(ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("closed with %v", err)
	}
	if p.stream.UUID != "" {
		t.Fatal("the handler must not see an unauthenticated stream")
	}
}

func TestPlivoStream(t *testing.T) {
	p := &player{done: make(chan struct{})}
	base := serve(t, &Server{Token: "s3cret", Handlers: map[string]Handler{"ai": p}, Provider: Twilio, Log: quiet()})
	if _, res, err := websocket.Dial(context.Background(), base+"/media?provider=plivo&mode=ai", nil); err == nil || res.StatusCode != 401 {
		t.Fatal("plivo carries its token on the URL and must present it")
	}
	c, _, err := websocket.Dial(context.Background(), base+"/media?provider=plivo&mode=ai&agentId=4&token=s3cret", nil)
	if err != nil {
		t.Fatal(err)
	}
	send(t, c, map[string]any{"event": "start", "start": map[string]any{"streamId": "st-1", "callId": "plivo-call"}})
	play := readJSON(t, c)
	media := play["media"].(map[string]any)
	if play["event"] != "playAudio" || media["contentType"] != "audio/x-mulaw" || media["sampleRate"] != float64(8000) {
		t.Fatalf("play %v", play)
	}
	if clr := readJSON(t, c); clr["event"] != "clearAudio" || clr["streamId"] != "st-1" {
		t.Fatalf("clear %v", clr)
	}
	c.Close(websocket.StatusNormalClosure, "")
	<-p.done
	if s := p.stream; s.Provider != Plivo || s.CallID != "plivo-call" || s.Params.Get("agentId") != "4" || s.Mode != "ai" {
		t.Fatalf("stream %+v", s)
	}
}
