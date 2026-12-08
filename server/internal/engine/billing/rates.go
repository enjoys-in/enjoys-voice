// Package billing prices calls against the rate book and charges prepaid
// balances, matching the Node engine's RatingService.
package billing

import (
	"math"
	"sort"
	"strings"
)

type Rate struct {
	Prefix        string
	SellPerMin    float64
	SetupFee      float64
	IncrementSecs int
	MinSecs       int
}

type Plan struct {
	ID       uint
	Currency string
	Default  bool
	// Rates sorted longest prefix first.
	Rates []Rate
}

type Charge struct {
	Cost       float64
	Currency   string
	Prefix     string
	BilledSecs int
}

// Book is an immutable snapshot of the rate plans.
type Book struct {
	plans     map[uint]*Plan
	defaultID uint
}

func NewBook(plans []Plan) *Book {
	b := &Book{plans: make(map[uint]*Plan, len(plans))}
	for i := range plans {
		p := &plans[i]
		sort.SliceStable(p.Rates, func(a, c int) bool { return len(p.Rates[a].Prefix) > len(p.Rates[c].Prefix) })
		b.plans[p.ID] = p
		if p.Default && b.defaultID == 0 {
			b.defaultID = p.ID
		}
	}
	if b.defaultID == 0 && len(plans) > 0 {
		lowest := plans[0].ID
		for _, p := range plans {
			lowest = min(lowest, p.ID)
		}
		b.defaultID = lowest
	}
	return b
}

// Rate prices a call of secs seconds to number on the user's plan (nil:
// the default plan). ok is false when the call is not billable.
func (b *Book) Rate(number string, secs int, planID *uint) (Charge, bool) {
	if secs <= 0 {
		return Charge{}, false
	}
	return b.charge(number, secs, planID)
}

// MinCharge is the least a call to number can cost, for the prepaid check.
func (b *Book) MinCharge(number string, planID *uint) (Charge, bool) {
	return b.charge(number, 1, planID)
}

// Affordable is the longest call to number that balance pays for, in
// seconds. ok is false when the call isn't rated or costs nothing per
// minute, so there is no limit.
func (b *Book) Affordable(number string, balance float64, planID *uint) (secs int, ok bool) {
	p := b.plan(planID)
	if p == nil {
		return 0, false
	}
	r := match(p, digits(number))
	if r == nil || r.SellPerMin <= 0 {
		return 0, false
	}
	increment := r.IncrementSecs
	if increment <= 0 {
		increment = 60
	}
	left := balance - r.SetupFee
	if left <= 0 {
		return 0, true
	}
	billed := int(math.Floor(left/r.SellPerMin*60+1e-9)) / increment * increment
	if billed < r.MinSecs {
		return 0, true
	}
	return billed, true
}

// Unrated reports a destination with no rate while a rate book exists.
func (b *Book) Unrated(number string, planID *uint) bool {
	p := b.plan(planID)
	if p == nil {
		return false
	}
	d := digits(number)
	return d != "" && match(p, d) == nil
}

func (b *Book) charge(number string, secs int, planID *uint) (Charge, bool) {
	p := b.plan(planID)
	if p == nil {
		return Charge{}, false
	}
	r := match(p, digits(number))
	if r == nil {
		return Charge{}, false
	}
	billed := billable(secs, r.IncrementSecs, r.MinSecs)
	return Charge{
		Cost:       round5(r.SetupFee + r.SellPerMin*float64(billed)/60),
		Currency:   p.Currency,
		Prefix:     r.Prefix,
		BilledSecs: billed,
	}, true
}

func (b *Book) plan(id *uint) *Plan {
	if id != nil {
		if p, ok := b.plans[*id]; ok {
			return p
		}
	}
	return b.plans[b.defaultID]
}

func match(p *Plan, d string) *Rate {
	if d == "" {
		return nil
	}
	for i := range p.Rates {
		if r := &p.Rates[i]; r.Prefix != "" && strings.HasPrefix(d, r.Prefix) {
			return r
		}
	}
	return nil
}

func billable(secs, increment, minimum int) int {
	if increment <= 0 {
		increment = 60
	}
	rounded := (secs + increment - 1) / increment * increment
	return max(rounded, minimum, 0)
}

func digits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func round5(v float64) float64 { return math.Round(v*1e5) / 1e5 }
