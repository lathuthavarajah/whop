package whopwebhook

import (
	"encoding/base64"
	"strings"
	"time"
)

// Option configures a Verifier.
type Option func(*Verifier)

// WithTolerance overrides the replay-protection timestamp tolerance window.
// Passing a zero or negative duration disables timestamp window checks.
func WithTolerance(d time.Duration) Option {
	return func(v *Verifier) {
		v.tolerance = d
	}
}

// WithClock overrides the clock used for timestamp window checks (useful in tests).
func WithClock(now func() time.Time) Option {
	return func(v *Verifier) {
		if now != nil {
			v.now = now
		}
	}
}

// WithAdditionalSecrets registers secondary valid signing secrets so endpoints
// can rotate Whop webhook secrets without dropping in-flight deliveries.
func WithAdditionalSecrets(secrets ...string) Option {
	return func(v *Verifier) {
		v.extraRawSecrets = append(v.extraRawSecrets, secrets...)
	}
}

// Verifier verifies and signs Standard Webhooks payloads using Whop's signing rules.
type Verifier struct {
	keys            [][]byte
	tolerance       time.Duration
	now             func() time.Time
	extraRawSecrets []string
}

// New constructs a Verifier from a Whop signing secret ("ws_...") or a Standard
// Webhooks secret ("whsec_...").
func New(secret string, opts ...Option) (*Verifier, error) {
	primary, err := parseSecret(secret)
	if err != nil {
		return nil, err
	}

	v := &Verifier{
		keys:      [][]byte{primary},
		tolerance: DefaultTolerance,
		now:       time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(v)
		}
	}
	for _, s := range v.extraRawSecrets {
		if strings.TrimSpace(s) == "" {
			continue
		}
		k, err := parseSecret(s)
		if err != nil {
			return nil, err
		}
		v.keys = append(v.keys, k)
	}
	v.extraRawSecrets = nil
	return v, nil
}

// parseSecret converts a configured secret string into raw HMAC key bytes.
//
// Whop secrets start with "ws_" and use the literal UTF-8 bytes of the full
// string (including the "ws_" prefix) directly as the HMAC-SHA256 key.
// Generic Standard Webhooks secrets starting with "whsec_" are base64-decoded
// after stripping the prefix.
func parseSecret(secret string) ([]byte, error) {
	s := strings.TrimSpace(secret)
	if s == "" {
		return nil, ErrEmptySecret
	}

	if strings.HasPrefix(s, "whsec_") {
		encoded := strings.TrimPrefix(s, "whsec_")
		if encoded == "" {
			return nil, ErrInvalidSecret
		}
		decoded, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			// Fall back to RawStdEncoding in case padding was omitted.
			decoded, err = base64.RawStdEncoding.DecodeString(encoded)
			if err != nil {
				return nil, ErrInvalidSecret
			}
		}
		if len(decoded) == 0 {
			return nil, ErrInvalidSecret
		}
		return decoded, nil
	}

	// Whop "ws_..." secrets and arbitrary raw secrets use literal UTF-8 bytes.
	return []byte(s), nil
}
