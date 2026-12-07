package money

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// DecimalString formats the amount in major currency units with exact
// fixed-point precision for its currency (for example, 1999 USD -> "19.99",
// -5 USD -> "-0.05", 500 JPY -> "500").
func (a Amount) DecimalString() string {
	exp, err := MinorUnitExponent(a.Currency)
	if err != nil {
		exp = 2
	}

	neg := a.Minor < 0
	var mag uint64
	if neg {
		if a.Minor == math.MinInt64 {
			mag = uint64(math.MaxInt64) + 1
		} else {
			mag = uint64(-a.Minor)
		}
	} else {
		mag = uint64(a.Minor)
	}

	digits := strconv.FormatUint(mag, 10)
	if exp == 0 {
		if neg {
			return "-" + digits
		}
		return digits
	}

	if len(digits) <= exp {
		digits = strings.Repeat("0", exp-len(digits)+1) + digits
	}
	split := len(digits) - exp
	out := digits[:split] + "." + digits[split:]
	if neg {
		return "-" + out
	}
	return out
}

// String formats the amount as "<decimal> <CURRENCY>", e.g. "19.99 USD".
func (a Amount) String() string {
	c, err := NormalizeCurrency(a.Currency)
	if err != nil {
		return fmt.Sprintf("%d %s", a.Minor, a.Currency)
	}
	return a.DecimalString() + " " + c
}
