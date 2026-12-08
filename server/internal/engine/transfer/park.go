package transfer

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dialplan"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dispatch"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/events"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/media"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
	"github.com/enjoys-in/enjoys-voice/api/pkg/mrf"
)

// ParkKey holds what is parked in a slot, shared by every engine on the
// same FreeSWITCH so any of them can pick it up.
const ParkKey = "park:slot:"

// takeScript deletes a slot only while it still holds the given channel.
var takeScript = redis.NewScript(`
local v = redis.call('GET', KEYS[1])
if v and string.find(v, ARGV[1], 1, true) then
  redis.call('DEL', KEYS[1])
  return 1
end
return 0`)

// Park holds transferred callers in numbered slots on hold music until
// someone dials the slot, or rings the person who parked them after
// Timeout.
type Park struct {
	s       *Service
	kv      redis.Cmdable
	lot     int
	slots   int
	timeout time.Duration
	moh     string
}

type parked struct {
	UUID   string `json:"uuid"`
	Caller string `json:"caller"`
	Name   string `json:"name,omitempty"`
	Parker string `json:"parker"`
	At     int64  `json:"at"`
}

// ParkedCall is a call waiting in a park slot.
type ParkedCall struct {
	Slot   string `json:"slot"`
	Caller string `json:"caller"`
	Name   string `json:"name,omitempty"`
	Parker string `json:"parker"`
	Since  int64  `json:"since"`
}

// ListParked reads the calls in the park lot, by slot.
func ListParked(ctx context.Context, kv redis.Cmdable) ([]ParkedCall, error) {
	var keys []string
	iter := kv.Scan(ctx, 0, ParkKey+"*", 100).Iterator()
	for iter.Next(ctx) {
		keys = append(keys, iter.Val())
	}
	if err := iter.Err(); err != nil || len(keys) == 0 {
		return []ParkedCall{}, err
	}
	sort.Strings(keys)
	vals, err := kv.MGet(ctx, keys...).Result()
	if err != nil {
		return nil, err
	}
	out := make([]ParkedCall, 0, len(keys))
	for i, v := range vals {
		raw, ok := v.(string)
		var p parked
		if !ok || json.Unmarshal([]byte(raw), &p) != nil {
			continue
		}
		out = append(out, ParkedCall{Slot: strings.TrimPrefix(keys[i], ParkKey), Caller: p.Caller, Name: p.Name, Parker: p.Parker, Since: p.At})
	}
	return out, nil
}

// EnablePark turns on call park with slots lot+1 .. lot+slots.
func (s *Service) EnablePark(kv redis.Cmdable, lot, slots int, timeout time.Duration, moh string) *Park {
	s.park = &Park{s: s, kv: kv, lot: lot, slots: slots, timeout: timeout, moh: moh}
	return s.park
}

// claim reserves slot, or the first free slot when slot is "".
func (p *Park) claim(ctx context.Context, l *Leg, parker, slot string) (string, error) {
	v, _ := json.Marshal(parked{UUID: l.EP.UUID, Caller: l.Number, Name: l.Name, Parker: parker, At: time.Now().Unix()})
	ttl := p.timeout + time.Minute
	try := func(n string) (bool, error) { return p.kv.SetNX(ctx, ParkKey+n, v, ttl).Result() }
	slots := []string{slot}
	if slot == "" {
		slots = slots[:0]
		for i := 1; i <= p.slots; i++ {
			slots = append(slots, strconv.Itoa(p.lot+i))
		}
	}
	for _, n := range slots {
		ok, err := try(n)
		if err != nil {
			return "", &drachtio.SipError{Status: 503, Reason: "Service Unavailable"}
		}
		if ok {
			return n, nil
		}
	}
	return "", &drachtio.SipError{Status: 486, Reason: "Busy Here"}
}

// hold keeps l parked in slot until they are picked up or hang up. After
// the timeout they ring the parker, then go to the parker's voicemail.
func (p *Park) hold(ctx context.Context, callID string, l *Leg, parker, slot string) string {
	log := p.s.Log.With("call_id", callID, "slot", slot, "parker", parker)
	log.Info("call parked")
	_ = l.EP.Set(ctx, map[string]string{"hangup_after_bridge": "true"})
	if err := l.EP.ExecuteAsync(ctx, "playback", p.moh); err != nil {
		log.Warn("park hold music failed", "err", err)
	}
	if p.s.Events != nil {
		p.s.Events.Notify(parker, events.Parked, events.Data{"callId": callID, "slot": slot, "caller": l.Number})
	}
	timer := time.NewTimer(p.timeout)
	defer timer.Stop()
	select {
	case <-l.Done():
		p.take(slot, l.EP.UUID)
		l.Release()
		return "missed"
	case <-ctx.Done():
		p.take(slot, l.EP.UUID)
		l.Release()
		return "ended"
	case <-timer.C:
	}
	if !p.take(slot, l.EP.UUID) {
		select {
		case <-l.Done():
		case <-ctx.Done():
		}
		l.Release()
		return "ended"
	}
	log.Info("parked call timed out: ringing parker")
	_, _ = l.EP.API(ctx, "uuid_break", l.EP.UUID, "all")
	if next, err := p.s.ring(ctx, parker, l, ""); err == nil {
		if err := l.EP.Bridge(ctx, next.EP); err == nil {
			media.RelayReinvites(next.Dialog, media.EndpointOffer(next.EP), log)
			return p.s.Bridge(callID, l, next).Run(ctx)
		}
		next.Release()
	}
	if status, ok := p.s.Dest.HandOff(ctx, callID, l, dialplan.Route{Type: dialplan.Voicemail, Target: parker}); ok {
		return status
	}
	l.Release()
	return "missed"
}

func (p *Park) take(slot, uuid string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), teardownTimeout)
	defer cancel()
	n, err := takeScript.Run(ctx, p.kv, []string{ParkKey + slot}, uuid).Int()
	return err == nil && n == 1
}

// Pickup connects a caller who dialled a park slot to the call parked
// there.
func (p *Park) Pickup(ctx context.Context, call *dispatch.Call, req *drachtio.Request, res *drachtio.Response) {
	slot := call.Route.Target
	log := p.s.Log.With("call_id", call.ID, "from", call.Caller, "slot", slot)
	raw, err := p.kv.GetDel(ctx, ParkKey+slot).Result()
	var pc parked
	if slot == "" || err != nil || json.Unmarshal([]byte(raw), &pc) != nil || pc.UUID == "" {
		if err != nil && !errors.Is(err, redis.Nil) {
			log.Warn("park lookup failed", "err", err)
		}
		log.Info("nothing parked")
		_ = res.Send(404, "Nothing Parked", nil)
		p.end(call.ID, "missed")
		return
	}
	restore := func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), teardownTimeout)
		defer cancel()
		p.kv.SetNX(rctx, ParkKey+slot, raw, p.timeout)
	}
	ms := p.s.Media()
	if ms == nil || !ms.Connected() {
		restore()
		_ = res.Send(503, "", nil)
		p.end(call.ID, "failed")
		return
	}
	ep, dlg, err := ms.ConnectCaller(ctx, req, mrf.ConnectOptions{})
	if err != nil {
		restore()
		log.Warn("pickup connect failed", "err", err)
		if !res.Finished() {
			_ = res.Send(480, "", nil)
		}
		p.end(call.ID, "failed")
		return
	}
	l := &Leg{Dialog: dlg, EP: ep, User: call.Caller, Number: call.Caller}
	_ = ep.Set(ctx, map[string]string{"hangup_after_bridge": "true"})
	if err := ep.BridgeUUID(ctx, pc.UUID); err != nil {
		log.Info("parked call gone", "err", err)
		l.Release()
		p.end(call.ID, "missed")
		return
	}
	media.RelayReinvites(dlg, media.EndpointOffer(ep), log)
	log.Info("parked call picked up", "caller", pc.Caller, "parker", pc.Parker)
	if err := p.s.Calls.SetStatus(ctx, call.ID, "answered"); err != nil {
		log.Warn("call log failed", "err", err)
	}
	select {
	case <-l.Done():
	case <-ctx.Done():
	}
	l.Release()
	p.end(call.ID, "ended")
}

func (p *Park) end(callID, status string) {
	ctx, cancel := context.WithTimeout(context.Background(), teardownTimeout)
	defer cancel()
	if err := p.s.Calls.End(ctx, callID, status, time.Now()); err != nil {
		p.s.Log.Warn("call log failed", "call_id", callID, "err", err)
	}
}
