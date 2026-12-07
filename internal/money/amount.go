package money

import "math"

// Amount represents an exact monetary value in integer minor units (for example,
// cents for USD, yen for JPY) paired with a normalized 3-letter ISO-4217 currency.
// Zero floating-point representation is used anywhere in this package.
type Amount struct {
	Minor    int64
	Currency string
}

// New constructs an Amount after validating and normalizing the currency code.
func New(minor int64, currency string) (Amount, error) {
	c, err := NormalizeCurrency(currency)
	if err != nil {
		return Amount{}, err
	}
	return Amount{Minor: minor, Currency: c}, nil
}

// Zero returns a zero-valued Amount for the given currency.
func Zero(currency string) (Amount, error) {
	return New(0, currency)
}

// IsZero reports whether the amount is zero.
func (a Amount) IsZero() bool {
	return a.Minor == 0
}

// IsNegative reports whether the amount is strictly negative.
func (a Amount) IsNegative() bool {
	return a.Minor < 0
}

// Neg returns the negated amount, checking for math.MinInt64 overflow.
func (a Amount) Neg() (Amount, error) {
	if a.Minor == math.MinInt64 {
		return Amount{}, ErrOverflow
	}
	return Amount{Minor: -a.Minor, Currency: a.Currency}, nil
}

// Add returns a + b, requiring identical normalized currencies and checking int64 overflow.
func (a Amount) Add(b Amount) (Amount, error) {
	ca, err := NormalizeCurrency(a.Currency)
	if err != nil {
		return Amount{}, err
	}
	cb, err := NormalizeCurrency(b.Currency)
	if err != nil {
		return Amount{}, err
	}
	if ca != cb {
		return Amount{}, ErrCurrencyMismatch
	}
	sum, ok := addInt64Checked(a.Minor, b.Minor)
	if !ok {
		return Amount{}, ErrOverflow
	}
	return Amount{Minor: sum, Currency: ca}, nil
}

// Sub returns a - b, requiring identical normalized currencies and checking int64 overflow.
func (a Amount) Sub(b Amount) (Amount, error) {
	ca, err := NormalizeCurrency(a.Currency)
	if err != nil {
		return Amount{}, err
	}
	cb, err := NormalizeCurrency(b.Currency)
	if err != nil {
		return Amount{}, err
	}
	if ca != cb {
		return Amount{}, ErrCurrencyMismatch
	}
	diff, ok := subInt64Checked(a.Minor, b.Minor)
	if !ok {
		return Amount{}, ErrOverflow
	}
	return Amount{Minor: diff, Currency: ca}, nil
}

func addInt64Checked(x, y int64) (int64, bool) {
	if y > 0 && x > math.MaxInt64-y {
		return 0, false
	}
	if y < 0 && x < math.MinInt64-y {
		return 0, false
	}
	return x + y, true
}

func subInt64Checked(x, y int64) (int64, bool) {
	if y < 0 && x > math.MaxInt64+y {
		return 0, false
	}
	if y > 0 && x < math.MinInt64+y {
		return 0, false
	}
	return x - y, true
}
