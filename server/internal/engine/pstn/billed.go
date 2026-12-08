package pstn

import (
	"context"
	"time"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/dialplan"
	"github.com/enjoys-in/enjoys-voice/api/pkg/drachtio"
)

// DialBilled calls number through the trunk on payer's account, offering
// localSDP, after the same rate and balance checks as payer's own calls,
// and shows payer's caller ID. The returned bill prices the talk time
// against callID once the call ends. Errors carry the SIP status to report.
func (s *Service) DialBilled(ctx context.Context, callID, payer, number, localSDP string) (*drachtio.Dialog, func(talk time.Duration), error) {
	number = dialplan.NormalizeE164(number)
	log := s.Log.With("call_id", callID, "payer", payer, "to", number)
	if !s.Trunk.Enabled() {
		return nil, nil, &drachtio.SipError{Status: 480, Reason: "No Trunk"}
	}
	sub, err := s.Subscribers.Get(ctx, payer)
	if err != nil {
		log.Warn("subscriber lookup failed", "err", err)
	}
	book := s.Rates.Book(ctx)
	if s.Billing.BlockUnrated && book.Unrated(number, sub.PlanID) {
		log.Warn("unrated destination blocked")
		return nil, nil, &drachtio.SipError{Status: 403, Reason: "Unrated Destination"}
	}
	limit, err := s.allowance(number, sub, book, log)
	if err != nil {
		return nil, nil, err
	}
	d, err := s.Originate(ctx, number, localSDP, sub.CallerID)
	if err != nil {
		return nil, nil, err
	}
	if limit > 0 {
		cut := time.AfterFunc(limit, func() {
			log.Info("prepaid balance used up, hanging up", "after", limit)
			tctx, cancel := context.WithTimeout(context.Background(), teardownTimeout)
			defer cancel()
			_ = d.Destroy(tctx, nil)
		})
		go func() {
			<-d.Done()
			cut.Stop()
		}()
	}
	bill := func(talk time.Duration) { s.bill(callID, payer, number, talk, sub.PlanID, book, log) }
	return d, bill, nil
}
