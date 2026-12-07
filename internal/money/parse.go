package money

import (
	"math"
	"strings"
)

// ParseDecimal parses an exact decimal string in major currency units (such as
// "50", "50.0", "19.99", or "-12.30") into an Amount in integer minor units.
//
// It operates purely on ASCII digits with overflow checks and never converts
// through float64. Trailing fractional zeros beyond the currency exponent are
// accepted (for example, "12.3400" in USD -> 1234), while non-zero excess
// fractional digits return ErrPrecisionLoss.
func ParseDecimal(raw string, currency string) (Amount, error) {
	c, err := NormalizeCurrency(currency)
	if err != nil {
		return Amount{}, err
	}
	exp, err := MinorUnitExponent(c)
	if err != nil {
		return Amount{}, err
	}

	minor, err := parseDecimalMinor(raw, exp)
	if err != nil {
		return Amount{}, err
	}
	return Amount{Minor: minor, Currency: c}, nil
}

func parseDecimalMinor(raw string, exp int) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, ErrInvalidDecimal
	}

	neg := false
	switch s[0] {
	case '-':
		neg = true
		s = s[1:]
	case '+':
		s = s[1:]
	}
	if s == "" {
		return 0, ErrInvalidDecimal
	}

	intPart := s
	fracPart := ""
	if dot := strings.IndexByte(s, '.'); dot >= 0 {
		intPart = s[:dot]
		fracPart = s[dot+1:]
		if strings.IndexByte(fracPart, '.') >= 0 {
			return 0, ErrInvalidDecimal
		}
	}

	if intPart == "" && fracPart == "" {
		return 0, ErrInvalidDecimal
	}
	if !allDigits(intPart) || !allDigits(fracPart) {
		return 0, ErrInvalidDecimal
	}

	// Reject any non-zero fractional digit beyond the currency's minor-unit precision.
	if len(fracPart) > exp {
		for i := exp; i < len(fracPart); i++ {
			if fracPart[i] != '0' {
				return 0, ErrPrecisionLoss
			}
		}
		fracPart = fracPart[:exp]
	}

	// Accumulate magnitude in uint64 to allow exact representation of math.MinInt64.
	var mag uint64
	limit := uint64(math.MaxInt64)
	if neg {
		limit = uint64(math.MaxInt64) + 1
	}

	for i := 0; i < len(intPart); i++ {
		d := uint64(intPart[i] - '0')
		if mag > (limit-d)/10 {
			return 0, ErrOverflow
		}
		mag = mag*10 + d
	}

	for i := 0; i < exp; i++ {
		var d uint64
		if i < len(fracPart) {
			d = uint64(fracPart[i] - '0')
		}
		if mag > (limit-d)/10 {
			return 0, ErrOverflow
		}
		mag = mag*10 + d
	}

	if mag == 0 {
		return 0, nil
	}
	if neg {
		if mag == uint64(math.MaxInt64)+1 {
			return math.MinInt64, nil
		}
		return -int64(mag), nil
	}
	return int64(mag), nil
}

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
