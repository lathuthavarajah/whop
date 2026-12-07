package money

import (
	"errors"
	"strings"
)

var (
	// ErrInvalidCurrency is returned when a currency code is not a valid 3-letter ISO-4217 code.
	ErrInvalidCurrency = errors.New("money: invalid currency code")
	// ErrCurrencyMismatch is returned when combining amounts with different currencies.
	ErrCurrencyMismatch = errors.New("money: currency mismatch")
	// ErrInvalidDecimal is returned when a decimal string cannot be parsed cleanly.
	ErrInvalidDecimal = errors.New("money: invalid decimal amount")
	// ErrPrecisionLoss is returned when a decimal has more fractional digits than the currency supports.
	ErrPrecisionLoss = errors.New("money: decimal exceeds currency minor-unit precision")
	// ErrOverflow is returned when an integer minor-unit calculation overflows int64.
	ErrOverflow = errors.New("money: int64 overflow")
)

// zeroDecimalCurrencies lists ISO-4217 currencies with 0 minor-unit decimal places.
var zeroDecimalCurrencies = map[string]struct{}{
	"BIF": {}, "CLP": {}, "DJF": {}, "GNF": {}, "JPY": {}, "KMF": {},
	"KRW": {}, "MGA": {}, "PYG": {}, "RWF": {}, "UGX": {}, "VND": {},
	"VUV": {}, "XAF": {}, "XOF": {}, "XPF": {},
}

// threeDecimalCurrencies lists ISO-4217 currencies with 3 minor-unit decimal places.
var threeDecimalCurrencies = map[string]struct{}{
	"BHD": {}, "IQD": {}, "JOD": {}, "KWD": {}, "LYD": {}, "OMR": {}, "TND": {},
}

// NormalizeCurrency validates and uppercases a 3-letter ASCII ISO-4217 code.
func NormalizeCurrency(code string) (string, error) {
	c := strings.TrimSpace(code)
	if len(c) != 3 {
		return "", ErrInvalidCurrency
	}
	var out [3]byte
	for i := 0; i < 3; i++ {
		b := c[i]
		if b >= 'a' && b <= 'z' {
			b -= 'a' - 'A'
		}
		if b < 'A' || b > 'Z' {
			return "", ErrInvalidCurrency
		}
		out[i] = b
	}
	return string(out[:]), nil
}

// MinorUnitExponent returns the number of fractional digits for an ISO-4217 currency.
// Most currencies (USD, EUR, GBP, CAD, AUD, etc.) use 2.
func MinorUnitExponent(currency string) (int, error) {
	c, err := NormalizeCurrency(currency)
	if err != nil {
		return 0, err
	}
	if _, ok := zeroDecimalCurrencies[c]; ok {
		return 0, nil
	}
	if _, ok := threeDecimalCurrencies[c]; ok {
		return 3, nil
	}
	return 2, nil
}
