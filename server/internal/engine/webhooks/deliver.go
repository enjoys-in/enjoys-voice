package webhooks

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	userAgent       = "CallnetWebhook/1"
	deliveryTimeout = 5 * time.Second
	maxAttempts     = 5
	firstRetry      = 10 * time.Second
	retryTick       = time.Second
	retryBatch      = 100
	maxResponse     = 64 << 10
)

// job is one queued delivery. Body holds the exact bytes that are signed
// and sent, so a retry is byte-for-byte the same request.
type job struct {
	WebhookID      uint            `json:"webhookId"`
	URL            string          `json:"url"`
	Secret         string          `json:"secret,omitempty"`
	Event          string          `json:"event"`
	IdempotencyKey string          `json:"idempotencyKey"`
	Timestamp      string          `json:"timestamp"`
	Body           json.RawMessage `json:"body"`
	Attempts       int             `json:"attempts,omitempty"`
}

// promoteScript moves retries that are due back onto the job list.
// KEYS: retry set, job list. ARGV: now ms, batch size.
var promoteScript = redis.NewScript(`
local due = redis.call('ZRANGEBYSCORE', KEYS[1], '-inf', ARGV[1], 'LIMIT', 0, tonumber(ARGV[2]))
for _, j in ipairs(due) do
  redis.call('ZREM', KEYS[1], j)
  redis.call('LPUSH', KEYS[2], j)
end
return #due
`)

var errBlockedAddress = errors.New("webhook address is not public")

type sender struct {
	client *http.Client
}

// newSender's client refuses to connect to non-public addresses unless
// allowPrivate, checked on the resolved IP so DNS cannot point a webhook
// inside the network.
func newSender(allowPrivate bool) *sender {
	dialer := &net.Dialer{Timeout: deliveryTimeout}
	if !allowPrivate {
		dialer.Control = func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || !public(ap.Addr()) {
				return errBlockedAddress
			}
			return nil
		}
	}
	return &sender{client: &http.Client{
		Timeout:   deliveryTimeout,
		Transport: &http.Transport{DialContext: dialer.DialContext, MaxIdleConnsPerHost: 2, IdleConnTimeout: 90 * time.Second},
	}}
}

func public(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsGlobalUnicast() && !a.IsPrivate()
}

// send POSTs the delivery; any non-2xx answer is a failure to retry.
func (s *sender) send(ctx context.Context, j *job) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, j.URL, bytes.NewReader(j.Body))
	if err != nil {
		return err
	}
	h := req.Header
	h.Set("Content-Type", "application/json")
	h.Set("User-Agent", userAgent)
	h.Set("X-Webhook-Id", strconv.FormatUint(uint64(j.WebhookID), 10))
	h.Set("X-Webhook-Event", j.Event)
	h.Set("X-Idempotency-Key", j.IdempotencyKey)
	h.Set("X-Webhook-Timestamp", j.Timestamp)
	if j.Secret != "" {
		mac := hmac.New(sha256.New, []byte(j.Secret))
		mac.Write(j.Body)
		h.Set("X-Webhook-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	res, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, maxResponse))
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return fmt.Errorf("HTTP %d", res.StatusCode)
	}
	return nil
}

func (d *Dispatcher) deliverLoop() {
	for {
		raw, err := d.rdb.BRPop(context.Background(), popWait, d.key(jobsKey)).Result()
		if errors.Is(err, redis.Nil) {
			continue
		}
		if err != nil {
			d.log.Warn("webhook queue unavailable", "err", err)
			time.Sleep(popWait)
			continue
		}
		d.deliver(raw[1])
	}
}

// deliver sends one job, scheduling a retry with doubling backoff when it
// fails, until maxAttempts.
func (d *Dispatcher) deliver(raw string) {
	var j job
	if err := json.Unmarshal([]byte(raw), &j); err != nil {
		d.log.Warn("webhook job unreadable", "err", err)
		return
	}
	log := d.log.With("webhook", j.WebhookID, "event", j.Event, "key", j.IdempotencyKey)
	err := d.sender.send(context.Background(), &j)
	if err == nil {
		return
	}
	j.Attempts++
	if j.Attempts >= maxAttempts || errors.Is(err, errBlockedAddress) {
		log.Warn("webhook dropped", "attempts", j.Attempts, "err", err)
		return
	}
	due := d.now().Add(firstRetry << (j.Attempts - 1))
	b, _ := json.Marshal(j)
	ctx, cancel := context.WithTimeout(context.Background(), loadWait)
	defer cancel()
	if rerr := d.rdb.ZAdd(ctx, d.key(retryKey), redis.Z{Score: float64(due.UnixMilli()), Member: b}).Err(); rerr != nil {
		log.Warn("webhook retry lost", "err", rerr)
		return
	}
	log.Info("webhook failed, will retry", "attempt", j.Attempts, "at", due.Format(time.RFC3339), "err", err)
}

func (d *Dispatcher) retryLoop() {
	tick := time.NewTicker(retryTick)
	defer tick.Stop()
	for range tick.C {
		ctx, cancel := context.WithTimeout(context.Background(), loadWait)
		if err := d.promote(ctx); err != nil {
			d.log.Warn("webhook retries not promoted", "err", err)
		}
		cancel()
	}
}

func (d *Dispatcher) promote(ctx context.Context) error {
	return promoteScript.Run(ctx, d.rdb, []string{d.key(retryKey), d.key(jobsKey)}, d.now().UnixMilli(), retryBatch).Err()
}
