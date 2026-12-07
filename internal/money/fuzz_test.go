package money

import (
	"math"
	"testing"
)

func FuzzRoundtripAmount(f *testing.F) {
	seeds := []int64{0, 1, -1, 5, -5, 1999, -1999, 5000, math.MaxInt64, math.MinInt64}
	currencies := []string{"USD", "JPY", "KWD"}
	for _, s := range seeds {
		for _, c := range currencies {
			f.Add(s, c)
		}
	}

	f.Fuzz(func(t *testing.T, minor int64, currency string) {
		amt, err := New(minor, currency)
		if err != nil {
			return
		}
		parsed, err := ParseDecimal(amt.DecimalString(), amt.Currency)
		if err != nil {
			t.Fatalf("roundtrip ParseDecimal(%q, %q) failed: %v", amt.DecimalString(), amt.Currency, err)
		}
		if parsed != amt {
			t.Fatalf("roundtrip mismatch: start=%+v formatted=%q parsed=%+v", amt, amt.DecimalString(), parsed)
		}
	})
}

func FuzzParseDecimalNoPanic(f *testing.F) {
	f.Add("19.99", "usd")
	f.Add("-0.000", "USD")
	f.Add("1500", "jpy")
	f.Add("92233720368547758.08", "usd")
	f.Add("..--++", "usd")

	f.Fuzz(func(t *testing.T, raw string, currency string) {
		amt, err := ParseDecimal(raw, currency)
		if err != nil {
			return
		}
		// Any successfully parsed amount must roundtrip cleanly.
		again, err := ParseDecimal(amt.DecimalString(), amt.Currency)
		if err != nil {
			t.Fatalf("re-parse of %q (%s) failed: %v", amt.DecimalString(), amt.Currency, err)
		}
		if again != amt {
			t.Fatalf("re-parse mismatch: got %+v, want %+v", again, amt)
		}
	})
}
