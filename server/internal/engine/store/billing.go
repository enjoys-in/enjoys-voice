package store

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/enjoys-in/enjoys-voice/api/internal/engine/billing"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
)

const debitReason = "call"

// RateBook serves the rate plans the API manages, reloaded after ttl.
type RateBook struct {
	db  *gorm.DB
	ttl time.Duration

	mu     sync.Mutex
	book   *billing.Book
	loaded time.Time
}

func NewRateBook(db *gorm.DB, ttl time.Duration) *RateBook { return &RateBook{db: db, ttl: ttl} }

// Book returns the current snapshot; on a reload error the previous one is
// kept, and with none yet an empty book (nothing billable).
func (r *RateBook) Book(ctx context.Context) *billing.Book {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.book != nil && time.Since(r.loaded) < r.ttl {
		return r.book
	}
	book, err := r.load(ctx)
	if err != nil {
		if r.book == nil {
			return billing.NewBook(nil)
		}
		return r.book
	}
	r.book, r.loaded = book, time.Now()
	return book
}

func (r *RateBook) load(ctx context.Context) (*billing.Book, error) {
	var plans []models.RatePlan
	if err := r.db.WithContext(ctx).Order("id").Find(&plans).Error; err != nil {
		return nil, err
	}
	var rates []models.Rate
	if err := r.db.WithContext(ctx).Find(&rates).Error; err != nil {
		return nil, err
	}
	byPlan := make(map[uint][]billing.Rate, len(plans))
	for _, rt := range rates {
		byPlan[rt.RatePlanID] = append(byPlan[rt.RatePlanID], billing.Rate{
			Prefix:        rt.Prefix,
			SellPerMin:    rt.SellPerMin,
			SetupFee:      rt.SetupFee,
			IncrementSecs: rt.IncrementSecs,
			MinSecs:       rt.MinSecs,
		})
	}
	out := make([]billing.Plan, 0, len(plans))
	for _, p := range plans {
		out = append(out, billing.Plan{ID: p.ID, Currency: p.Currency, Default: p.Default, Rates: byPlan[p.ID]})
	}
	return billing.NewBook(out), nil
}

// Subscriber is what an outbound call needs to know about the caller.
type Subscriber struct {
	PlanID *uint
	// CallerID is the user's verified own number, "" if none or expired.
	CallerID string
	Balance  float64
}

type Subscribers struct {
	db        *gorm.DB
	verifyTTL time.Duration
}

func NewSubscribers(db *gorm.DB, verifyTTL time.Duration) *Subscribers {
	return &Subscribers{db: db, verifyTTL: verifyTTL}
}

func (s *Subscribers) Get(ctx context.Context, ext string) (Subscriber, error) {
	var row struct {
		RatePlanID       *uint
		OutboundCallerID string
		CallerIDVerified bool
		VerifiedAt       *time.Time
	}
	err := s.db.WithContext(ctx).Raw(`
		SELECT rate_plan_id, COALESCE(outbound_caller_id, '') AS outbound_caller_id,
		       COALESCE(caller_id_verified, false) AS caller_id_verified, caller_id_verified_at AS verified_at
		  FROM user_settings WHERE extension = ? LIMIT 1`, ext).Scan(&row).Error
	if err != nil {
		return Subscriber{}, err
	}
	sub := Subscriber{PlanID: row.RatePlanID}
	fresh := s.verifyTTL <= 0 || (row.VerifiedAt != nil && time.Since(*row.VerifiedAt) < s.verifyTTL)
	if row.CallerIDVerified && fresh {
		sub.CallerID = row.OutboundCallerID
	}
	err = s.db.WithContext(ctx).Raw(`SELECT COALESCE(balance, 0) FROM user_balances WHERE extension = ?`, ext).Scan(&sub.Balance).Error
	return sub, err
}

// Mobile is the phone to ring when the user's apps can't take a call: the
// number they set for the Browser → Phone fallback, else their account
// mobile. It is "" while the fallback is off.
func (s *Subscribers) Mobile(ctx context.Context, ext string) (string, error) {
	var row struct {
		Enabled bool
		Number  string
		Code    string
		Account string
	}
	err := s.db.WithContext(ctx).Raw(`
		SELECT COALESCE(s.pstn_enabled, FALSE) AS enabled, COALESCE(s.pstn_mobile, '') AS number,
		       COALESCE(s.pstn_country_code, '') AS code, COALESCE(u.mobile, '') AS account
		  FROM users u LEFT JOIN user_settings s ON s.extension = u.extension
		 WHERE u.extension = ? LIMIT 1`, ext).Scan(&row).Error
	if err != nil || !row.Enabled {
		return "", err
	}
	if n := strings.TrimSpace(row.Number); n != "" {
		return withCountryCode(n, row.Code), nil
	}
	return row.Account, nil
}

// withCountryCode makes a local number international; numbers already
// starting with + are kept.
func withCountryCode(number, code string) string {
	if strings.HasPrefix(number, "+") {
		return number
	}
	digits := strings.TrimLeft(lastDigits(number, len(number)), "0")
	code = strings.TrimSpace(code)
	if code == "" {
		return digits
	}
	if !strings.HasPrefix(code, "+") {
		code = "+" + code
	}
	return code + digits
}

// InboundTarget finds where a PSTN call to number goes: the forwarding target
// (else the extension) of the user who turned on Phone → Browser forwarding
// for that number, or for their account mobile when they set no number.
// Numbers match on their last ten digits, as in Node.
func (s *Subscribers) InboundTarget(ctx context.Context, number string) (string, error) {
	_, target, err := s.InboundRoute(ctx, number)
	return target, err
}

// InboundRoute is InboundTarget with the number's owner as well.
func (s *Subscribers) InboundRoute(ctx context.Context, number string) (owner, target string, err error) {
	key := lastDigits(number, 10)
	if key == "" {
		return "", "", nil
	}
	var rows []struct {
		Extension string
		Mobile    string
		Target    string
	}
	like := "%" + key[len(key)-4:]
	err = s.db.WithContext(ctx).Raw(`
		SELECT u.extension,
		       COALESCE(NULLIF(s.pstn_forward_number, ''), u.mobile, '') AS mobile,
		       COALESCE(s.pstn_forward_target, '') AS target
		  FROM users u JOIN user_settings s ON s.extension = u.extension
		 WHERE s.pstn_forward_enabled = TRUE
		   AND COALESCE(NULLIF(s.pstn_forward_number, ''), u.mobile, '') LIKE ?`, like).Scan(&rows).Error
	if err != nil {
		return "", "", err
	}
	for _, r := range rows {
		if lastDigits(r.Mobile, 10) == key {
			if r.Target != "" {
				return r.Extension, r.Target, nil
			}
			return r.Extension, r.Extension, nil
		}
	}
	return "", "", nil
}

func lastDigits(s string, n int) string {
	d := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			d = append(d, s[i])
		}
	}
	if len(d) > n {
		d = d[len(d)-n:]
	}
	if len(d) < 4 {
		return ""
	}
	return string(d)
}

// Ledger charges prepaid balances.
type Ledger struct {
	db *gorm.DB
}

func NewLedger(db *gorm.DB) *Ledger { return &Ledger{db: db} }

// Debit charges ext for a call at most once per call id.
func (l *Ledger) Debit(ctx context.Context, ext, callID string, amount float64, currency string) error {
	amount = math.Round(amount*1e4) / 1e4
	if ext == "" || callID == "" || amount <= 0 {
		return errors.New("billing: invalid debit")
	}
	return l.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var n int64
		if err := tx.Raw(`SELECT COUNT(*) FROM balance_txns WHERE call_id = ? AND reason = ?`, callID, debitReason).Scan(&n).Error; err != nil || n > 0 {
			return err
		}
		if err := tx.Exec(`INSERT INTO balance_txns (extension, amount, currency, reason, call_id, created_at)
			VALUES (?, ?, ?, ?, ?, NOW())`, ext, -amount, currency, debitReason, callID).Error; err != nil {
			return err
		}
		return tx.Exec(`
			INSERT INTO user_balances (extension, currency, balance, updated_at) VALUES (?, ?, ?, NOW())
			ON CONFLICT (extension) DO UPDATE SET
			  balance = user_balances.balance - ?,
			  currency = COALESCE(NULLIF(user_balances.currency, ''), EXCLUDED.currency),
			  updated_at = NOW()`, ext, currency, -amount, amount).Error
	})
}
