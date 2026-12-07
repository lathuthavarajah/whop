package whopwebhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Envelope carries the verified Standard Webhooks metadata extracted from headers.
type Envelope struct {
	ID        string
	Timestamp int64
}

// Verify checks that headers contain valid Standard Webhooks metadata within
// the configured replay window and that at least one v1 signature matches the
// raw unread request body.
func (v *Verifier) Verify(rawBody []byte, headers http.Header) error {
	_, err := v.VerifyEnvelope(rawBody, headers)
	return err
}

// VerifyEnvelope verifies rawBody and headers and returns the parsed Envelope
// on success so callers can immediately log or deduplicate by webhook-id.
func (v *Verifier) VerifyEnvelope(rawBody []byte, headers http.Header) (Envelope, error) {
	msgID, tsStr, sigHeader, err := extractHeaders(headers)
	if err != nil {
		return Envelope{}, err
	}

	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return Envelope{}, ErrInvalidTimestamp
	}

	if v.tolerance > 0 {
		now := v.now()
		sentAt := time.Unix(ts, 0)
		skew := now.Sub(sentAt)
		if skew < 0 {
			skew = -skew
		}
		if skew > v.tolerance {
			return Envelope{}, ErrTimestampOutOfWindow
		}
	}

	if !v.matchSignatureHeader(sigHeader, msgID, tsStr, rawBody) {
		return Envelope{}, ErrInvalidSignature
	}

	return Envelope{ID: msgID, Timestamp: ts}, nil
}

// computeSignature computes the raw HMAC-SHA256 digest over
// "{webhook-id}.{webhook-timestamp}.{raw-body}" per Standard Webhooks.
func computeSignature(key []byte, msgID, timestamp string, rawBody []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(msgID))
	mac.Write([]byte{'.'})
	mac.Write([]byte(timestamp))
	mac.Write([]byte{'.'})
	mac.Write(rawBody)
	return mac.Sum(nil)
}

// matchSignatureHeader returns true if any space-separated "v1,<base64>" token
// in sigHeader matches any configured signing key using constant-time equality.
func (v *Verifier) matchSignatureHeader(sigHeader, msgID, timestamp string, rawBody []byte) bool {
	// Precompute expected MACs for each configured key (typically 1, or 2 during rotation).
	expected := make([][]byte, len(v.keys))
	for i, key := range v.keys {
		expected[i] = computeSignature(key, msgID, timestamp, rawBody)
	}

	for _, token := range strings.Fields(sigHeader) {
		version, encoded, ok := strings.Cut(token, ",")
		if !ok || version != "v1" || encoded == "" {
			continue
		}
		received, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			continue
		}
		for _, exp := range expected {
			if hmac.Equal(received, exp) {
				return true
			}
		}
	}
	return false
}

// extractHeaders fetches the three frozen Standard Webhooks headers from h.
func extractHeaders(h http.Header) (msgID, timestamp, sigHeader string, err error) {
	msgID = strings.TrimSpace(h.Get(HeaderID))
	timestamp = strings.TrimSpace(h.Get(HeaderTimestamp))
	sigHeader = strings.TrimSpace(h.Get(HeaderSignature))
	if msgID == "" || timestamp == "" || sigHeader == "" {
		return "", "", "", ErrMissingHeaders
	}
	return msgID, timestamp, sigHeader, nil
}
