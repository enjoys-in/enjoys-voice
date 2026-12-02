package webhooks

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/store"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

type received struct {
	header http.Header
	body   []byte
}

func receiver(t *testing.T, status int) (*httptest.Server, func() []received) {
	var mu sync.Mutex
	var got []received
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, received{r.Header.Clone(), b})
		mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []received {
		mu.Lock()
		defer mu.Unlock()
		return append([]received(nil), got...)
	}
}

func TestSendSignsTheExactBody(t *testing.T) {
	srv, got := receiver(t, http.StatusNoContent)
	j := &job{WebhookID: 3, URL: srv.URL, Secret: "s3cret", Event: Answered, IdempotencyKey: "3:c1:call.answered",
		Timestamp: "2026-11-30T10:00:00Z", Body: json.RawMessage(`{"event":"call.answered"}`)}
	if err := newSender(true).send(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	r := got()[0]
	mac := hmac.New(sha256.New, []byte("s3cret"))
	mac.Write(j.Body)
	want := map[string]string{
		"X-Webhook-Signature": "sha256=" + hex.EncodeToString(mac.Sum(nil)),
		"X-Webhook-Id":        "3",
		"X-Webhook-Event":     Answered,
		"X-Idempotency-Key":   "3:c1:call.answered",
		"X-Webhook-Timestamp": "2026-11-30T10:00:00Z",
		"User-Agent":          userAgent,
		"Content-Type":        "application/json",
	}
	for k, v := range want {
		if r.header.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, r.header.Get(k), v)
		}
	}
	if string(r.body) != `{"event":"call.answered"}` {
		t.Fatalf("body %s", r.body)
	}

	j.Secret = ""
	_ = newSender(true).send(context.Background(), j)
	if got()[1].header.Get("X-Webhook-Signature") != "" {
		t.Fatal("no secret, no signature")
	}
}

func TestSendRefusesPrivateAddresses(t *testing.T) {
	srv, got := receiver(t, http.StatusOK)
	err := newSender(false).send(context.Background(), &job{URL: srv.URL, Body: json.RawMessage(`{}`)})
	if !errors.Is(err, errBlockedAddress) || len(got()) != 0 {
		t.Fatalf("loopback must be refused: %v", err)
	}
	for addr, want := range map[string]bool{
		"8.8.8.8": true, "2606:4700::1111": true, "10.1.2.3": false, "192.168.1.1": false, "172.16.0.1": false,
		"127.0.0.1": false, "169.254.169.254": false, "::1": false, "fd00::1": false, "::ffff:10.0.0.1": false, "0.0.0.0": false,
	} {
		if got := public(netip.MustParseAddr(addr)); got != want {
			t.Errorf("public(%s) = %v", addr, got)
		}
	}
}

func TestSendFailsOnErrorStatus(t *testing.T) {
	srv, _ := receiver(t, http.StatusInternalServerError)
	if err := newSender(true).send(context.Background(), &job{URL: srv.URL, Body: json.RawMessage(`{}`)}); err == nil {
		t.Fatal("a 500 must be retried")
	}
}

func TestForStatus(t *testing.T) {
	if ForStatus("ended") != Completed || ForStatus("ringing") != Ringing || ForStatus("voicemail") != Voicemail || ForStatus("declined") != Missed || ForStatus("held") != "" {
		t.Fatal("status mapping")
	}
}

type fakeStore struct {
	call  *store.CallRecord
	users map[string]string
	hooks []store.Webhook
}

func (f *fakeStore) Call(context.Context, string) (*store.CallRecord, error) { return f.call, nil }

func (f *fakeStore) Extensions(_ context.Context, parties ...string) ([]string, error) {
	var out []string
	for _, p := range parties {
		if ext, ok := f.users[p]; ok {
			out = append(out, ext)
		}
	}
	return out, nil
}

func (f *fakeStore) Enabled(_ context.Context, owners []string) ([]store.Webhook, error) {
	var out []store.Webhook
	for _, h := range f.hooks {
		for _, o := range owners {
			if h.Owner == o {
				out = append(out, h)
			}
		}
	}
	return out, nil
}

func valkey(t *testing.T) (redis.UniversalClient, string) {
	addr := os.Getenv("ACD_TEST_VALKEY")
	if addr == "" {
		t.Skip("set ACD_TEST_VALKEY=host:port to run against Valkey")
	}
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	prefix := fmt.Sprintf("test%d:", time.Now().UnixNano())
	t.Cleanup(func() {
		ctx := context.Background()
		if keys, _ := rdb.Keys(ctx, prefix+"*").Result(); len(keys) > 0 {
			rdb.Del(ctx, keys...)
		}
		rdb.Close()
	})
	return rdb, prefix
}

func TestDispatchQueuesRetriesAndDelivers(t *testing.T) {
	rdb, prefix := valkey(t)
	ctx := context.Background()
	ok, got := receiver(t, http.StatusOK)
	down, _ := receiver(t, http.StatusServiceUnavailable)

	ended := time.Date(2026, 11, 30, 10, 1, 5, 0, time.UTC)
	st := &fakeStore{
		call: &store.CallRecord{ID: "c1", From: "1001", To: "+15551234567", FromName: "Alice", Direction: "outbound", Status: "ended",
			StartedAt: time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC), EndedAt: &ended, Duration: 65, FromExt: "1001", Cost: 0.12, Currency: "USD"},
		users: map[string]string{"1001": "1001"},
		hooks: []store.Webhook{
			{ID: 1, Owner: "1001", URL: ok.URL, Secret: "k", Events: []string{Completed}},
			{ID: 2, Owner: "1001", URL: down.URL},
			{ID: 3, Owner: "1001", URL: ok.URL, Events: []string{Ringing}},
		},
	}
	d := newDispatcher(st, rdb, newSender(true), quiet())
	d.prefix = prefix

	if err := d.dispatch(ctx, "c1", Completed); err != nil {
		t.Fatal(err)
	}
	if err := d.dispatch(ctx, "c1", Completed); err != nil {
		t.Fatal(err)
	}
	jobs, _ := rdb.LRange(ctx, prefix+jobsKey, 0, -1).Result()
	if len(jobs) != 2 {
		t.Fatalf("one job per subscribed webhook, once per event: %d", len(jobs))
	}

	for range 2 {
		raw, err := rdb.RPop(ctx, prefix+jobsKey).Result()
		if err != nil {
			t.Fatal(err)
		}
		d.deliver(raw)
	}
	deliveries := got()
	if len(deliveries) != 1 {
		t.Fatalf("deliveries %d", len(deliveries))
	}
	var p payload
	if err := json.Unmarshal(deliveries[0].body, &p); err != nil {
		t.Fatal(err)
	}
	if p.Event != Completed || p.IdempotencyKey != "1:c1:call.completed" || p.WebhookID != 1 || p.Owner != "1001" ||
		p.Call.Duration != 65 || p.Call.EndTime != "2026-11-30T10:01:05Z" || p.Call.Cost != 0.12 || p.Call.FromExt != "1001" {
		t.Fatalf("payload %+v", p)
	}

	retries, _ := rdb.ZRangeWithScores(ctx, prefix+retryKey, 0, -1).Result()
	if len(retries) != 1 {
		t.Fatalf("the failed delivery must be scheduled for retry: %v", retries)
	}
	var r job
	_ = json.Unmarshal([]byte(retries[0].Member.(string)), &r)
	if r.WebhookID != 2 || r.Attempts != 1 {
		t.Fatalf("retry %+v", r)
	}

	if err := d.promote(ctx); err != nil {
		t.Fatal(err)
	}
	if n, _ := rdb.LLen(ctx, prefix+jobsKey).Result(); n != 0 {
		t.Fatal("a retry must wait for its backoff")
	}
	d.now = func() time.Time { return time.Now().Add(firstRetry + time.Second) }
	if err := d.promote(ctx); err != nil {
		t.Fatal(err)
	}
	if n, _ := rdb.LLen(ctx, prefix+jobsKey).Result(); n != 1 {
		t.Fatal("a due retry must be back on the queue")
	}

	raw, _ := rdb.RPop(ctx, prefix+jobsKey).Result()
	r.Attempts = maxAttempts - 1
	b, _ := json.Marshal(r)
	d.deliver(string(b))
	if n, _ := rdb.ZCard(ctx, prefix+retryKey).Result(); n != 0 || raw == "" {
		t.Fatal("the last attempt must not be retried")
	}
}

func TestDispatchSkipsOutsiders(t *testing.T) {
	rdb, prefix := valkey(t)
	st := &fakeStore{
		call:  &store.CallRecord{ID: "c2", From: "+15550001111", To: "+15550002222", Status: "ringing"},
		hooks: []store.Webhook{{ID: 1, Owner: "1001", URL: "http://x"}},
	}
	d := newDispatcher(st, rdb, newSender(true), quiet())
	d.prefix = prefix
	if err := d.dispatch(context.Background(), "c2", Ringing); err != nil {
		t.Fatal(err)
	}
	if n, _ := rdb.LLen(context.Background(), prefix+jobsKey).Result(); n != 0 {
		t.Fatal("a call with no local user fires nothing")
	}
}
