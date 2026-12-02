package billing

import "testing"

func book() *Book {
	return NewBook([]Plan{
		{ID: 1, Currency: "USD", Default: true, Rates: []Rate{
			{Prefix: "1", SellPerMin: 0.01, IncrementSecs: 60},
			{Prefix: "91", SellPerMin: 0.02, IncrementSecs: 6, MinSecs: 30},
			{Prefix: "9198", SellPerMin: 0.03, SetupFee: 0.005, IncrementSecs: 1},
		}},
		{ID: 2, Currency: "INR", Rates: []Rate{{Prefix: "91", SellPerMin: 1.2, IncrementSecs: 60}}},
	})
}

func TestRate(t *testing.T) {
	b := book()
	two := uint(2)
	missing := uint(99)
	cases := []struct {
		number string
		secs   int
		plan   *uint
		want   Charge
		ok     bool
	}{
		{"+14155550100", 61, nil, Charge{Cost: 0.02, Currency: "USD", Prefix: "1", BilledSecs: 120}, true},
		{"+919000000000", 10, nil, Charge{Cost: 0.01, Currency: "USD", Prefix: "91", BilledSecs: 30}, true},
		{"+919876543210", 90, nil, Charge{Cost: 0.05, Currency: "USD", Prefix: "9198", BilledSecs: 90}, true},
		{"+919876543210", 30, &two, Charge{Cost: 1.2, Currency: "INR", Prefix: "91", BilledSecs: 60}, true},
		{"+14155550100", 30, &missing, Charge{Cost: 0.01, Currency: "USD", Prefix: "1", BilledSecs: 60}, true},
		{"+447911123456", 30, nil, Charge{}, false},
		{"+14155550100", 0, nil, Charge{}, false},
	}
	for _, c := range cases {
		got, ok := b.Rate(c.number, c.secs, c.plan)
		if ok != c.ok || got != c.want {
			t.Errorf("%s %ds: got %+v %v want %+v %v", c.number, c.secs, got, ok, c.want, c.ok)
		}
	}
}

func TestMinChargeAndUnrated(t *testing.T) {
	b := book()
	if c, ok := b.MinCharge("+919000000000", nil); !ok || c.Cost != 0.01 {
		t.Fatalf("min charge %+v %v", c, ok)
	}
	if !b.Unrated("+447911123456", nil) || b.Unrated("+14155550100", nil) {
		t.Fatal("unrated detection")
	}
	if NewBook(nil).Unrated("+447911123456", nil) {
		t.Fatal("without a rate book nothing is unrated")
	}
}
