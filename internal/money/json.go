package money

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Decimal preserves an unparsed major-unit monetary value from JSON payloads
// (such as Whop's `amount: 50.0` or `"49.99"`) so it can be converted into an
// exact minor-unit Amount once the sibling currency field is known.
type Decimal struct {
	raw string
}

// ParseJSONNumber converts a json.Number representing major currency units
// directly into an exact minor-unit Amount without going through float64.
func ParseJSONNumber(n json.Number, currency string) (Amount, error) {
	return ParseDecimal(n.String(), currency)
}

// UnmarshalJSON accepts either a JSON number (50.0) or a JSON string ("50.0").
// Null leaves the Decimal empty.
func (d *Decimal) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		d.raw = ""
		return nil
	}

	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return ErrInvalidDecimal
		}
		d.raw = strings.TrimSpace(s)
		return nil
	}

	// Validate JSON number syntax via json.Decoder with UseNumber so no float64 is used.
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var num json.Number
	if err := dec.Decode(&num); err != nil {
		return ErrInvalidDecimal
	}
	d.raw = num.String()
	return nil
}

// MarshalJSON encodes the preserved decimal value as a JSON string.
func (d Decimal) MarshalJSON() ([]byte, error) {
	if d.raw == "" {
		return []byte("null"), nil
	}
	return json.Marshal(d.raw)
}

// IsEmpty reports whether the JSON field was absent or null.
func (d Decimal) IsEmpty() bool {
	return d.raw == ""
}

// String returns the raw decimal representation.
func (d Decimal) String() string {
	return d.raw
}

// ToAmount parses the raw decimal into an exact minor-unit Amount for currency.
func (d Decimal) ToAmount(currency string) (Amount, error) {
	return ParseDecimal(d.raw, currency)
}
