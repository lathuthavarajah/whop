package money

import (
	"encoding/json"
	"errors"
	"math"
	"testing"
)

func TestParseDecimal(t *testing.T) {
	tests := []struct {
		name     string
		raw      string
		currency string
		want     int64
		wantCurr string
		wantErr  error
	}{
		{name: "whole dollars", raw: "50", currency: "usd", want: 5000, wantCurr: "USD"},
		{name: "whop float zero", raw: "50.0", currency: "USD", want: 5000, wantCurr: "USD"},
		{name: "classic float trap 19.99", raw: "19.99", currency: "usd", want: 1999, wantCurr: "USD"},
		{name: "single cent", raw: "0.01", currency: "usd", want: 1, wantCurr: "USD"},
		{name: "leading dot", raw: ".5", currency: "usd", want: 50, wantCurr: "USD"},
		{name: "negative amount", raw: "-12.30", currency: "eur", want: -1230, wantCurr: "EUR"},
		{name: "negative zero", raw: "-0.00", currency: "usd", want: 0, wantCurr: "USD"},
		{name: "plus prefix", raw: "+4.20", currency: "gbp", want: 420, wantCurr: "GBP"},
		{name: "trailing harmless zeros", raw: "12.34000", currency: "usd", want: 1234, wantCurr: "USD"},
		{name: "zero decimal currency jpy", raw: "1500", currency: "jpy", want: 1500, wantCurr: "JPY"},
		{name: "zero decimal currency trailing zero", raw: "1500.00", currency: "JPY", want: 1500, wantCurr: "JPY"},
		{name: "three decimal currency kwd", raw: "1.235", currency: "kwd", want: 1235, wantCurr: "KWD"},
		{name: "max int64 usd", raw: "92233720368547758.07", currency: "usd", want: math.MaxInt64, wantCurr: "USD"},
		{name: "min int64 usd", raw: "-92233720368547758.08", currency: "usd", want: math.MinInt64, wantCurr: "USD"},
		{name: "precision loss usd", raw: "1.234", currency: "usd", wantErr: ErrPrecisionLoss},
		{name: "precision loss jpy", raw: "100.5", currency: "jpy", wantErr: ErrPrecisionLoss},
		{name: "overflow positive", raw: "92233720368547758.08", currency: "usd", wantErr: ErrOverflow},
		{name: "overflow negative", raw: "-92233720368547758.09", currency: "usd", wantErr: ErrOverflow},
		{name: "empty input", raw: "", currency: "usd", wantErr: ErrInvalidDecimal},
		{name: "multiple dots", raw: "1.2.3", currency: "usd", wantErr: ErrInvalidDecimal},
		{name: "non numeric", raw: "12.3a", currency: "usd", wantErr: ErrInvalidDecimal},
		{name: "bad currency", raw: "10.00", currency: "US", wantErr: ErrInvalidCurrency},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseDecimal(tc.raw, tc.currency)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("ParseDecimal(%q, %q) err = %v, want %v", tc.raw, tc.currency, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseDecimal(%q, %q) unexpected err = %v", tc.raw, tc.currency, err)
			}
			if got.Minor != tc.want || got.Currency != tc.wantCurr {
				t.Fatalf("ParseDecimal(%q, %q) = %+v, want {%d %s}", tc.raw, tc.currency, got, tc.want, tc.wantCurr)
			}
		})
	}
}

func TestDecimalJSONUnmarshal(t *testing.T) {
	type payload struct {
		Amount   Decimal `json:"amount"`
		Fee      Decimal `json:"fee"`
		Currency string  `json:"currency"`
	}

	raw := `{"amount": 50.0, "fee": "1.75", "currency": "usd"}`
	var p payload
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatalf("json.Unmarshal failed: %v", err)
	}

	amt, err := p.Amount.ToAmount(p.Currency)
	if err != nil {
		t.Fatalf("Amount.ToAmount failed: %v", err)
	}
	if amt.Minor != 5000 || amt.Currency != "USD" {
		t.Fatalf("got %+v, want 5000 USD", amt)
	}

	fee, err := p.Fee.ToAmount(p.Currency)
	if err != nil {
		t.Fatalf("Fee.ToAmount failed: %v", err)
	}
	if fee.Minor != 175 || fee.Currency != "USD" {
		t.Fatalf("got %+v, want 175 USD", fee)
	}

	// Null field should remain empty without error.
	var nullPayload struct {
		Amount Decimal `json:"amount"`
	}
	if err := json.Unmarshal([]byte(`{"amount": null}`), &nullPayload); err != nil {
		t.Fatalf("null unmarshal failed: %v", err)
	}
	if !nullPayload.Amount.IsEmpty() {
		t.Fatalf("expected empty decimal for null, got %q", nullPayload.Amount.String())
	}
}

func TestAmountArithmeticAndFormat(t *testing.T) {
	a, _ := New(1999, "usd")
	b, _ := New(1, "USD")

	sum, err := a.Add(b)
	if err != nil {
		t.Fatalf("Add failed: %v", err)
	}
	if sum.Minor != 2000 || sum.String() != "20.00 USD" {
		t.Fatalf("sum = %s, want 20.00 USD", sum.String())
	}

	diff, err := b.Sub(a)
	if err != nil {
		t.Fatalf("Sub failed: %v", err)
	}
	if diff.DecimalString() != "-19.98" {
		t.Fatalf("diff = %q, want -19.98", diff.DecimalString())
	}

	eur, _ := New(100, "eur")
	if _, err := a.Add(eur); !errors.Is(err, ErrCurrencyMismatch) {
		t.Fatalf("expected ErrCurrencyMismatch, got %v", err)
	}

	maxAmt, _ := New(math.MaxInt64, "usd")
	if _, err := maxAmt.Add(b); !errors.Is(err, ErrOverflow) {
		t.Fatalf("expected ErrOverflow, got %v", err)
	}

	minAmt, _ := New(math.MinInt64, "usd")
	if _, err := minAmt.Neg(); !errors.Is(err, ErrOverflow) {
		t.Fatalf("expected ErrOverflow on MinInt64.Neg(), got %v", err)
	}
	if got := minAmt.DecimalString(); got != "-92233720368547758.08" {
		t.Fatalf("MinInt64 DecimalString = %q", got)
	}

	smallNeg, _ := New(-5, "usd")
	if got := smallNeg.DecimalString(); got != "-0.05" {
		t.Fatalf("smallNeg = %q, want -0.05", got)
	}

	jpy, _ := New(500, "jpy")
	if got := jpy.String(); got != "500 JPY" {
		t.Fatalf("jpy = %q, want 500 JPY", got)
	}
}
