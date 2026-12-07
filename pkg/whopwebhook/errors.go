// Package whopwebhook verifies and signs Whop Standard Webhooks requests with
// zero external dependencies.
//
// Whop issues signing secrets prefixed with "ws_" and uses the raw UTF-8 bytes
// of the entire secret string directly as the HMAC-SHA256 key, rather than
// base64-decoding a "whsec_" suffix as generic Standard Webhooks libraries do.
// This package supports both formats cleanly.
package whopwebhook

import (
	"errors"
	"time"
)

const (
	// HeaderID is the Standard Webhooks unique message identifier header.
	HeaderID = "webhook-id"
	// HeaderTimestamp is the Standard Webhooks Unix epoch seconds header.
	HeaderTimestamp = "webhook-timestamp"
	// HeaderSignature is the Standard Webhooks space-separated signature list header.
	HeaderSignature = "webhook-signature"

	// DefaultTolerance is the default replay-protection window (+/- 5 minutes).
	DefaultTolerance = 5 * time.Minute

	// DefaultMaxBodyBytes caps request body reads in HTTP middleware (1 MiB).
	DefaultMaxBodyBytes int64 = 1 << 20
)

var (
	// ErrEmptySecret is returned when constructing a Verifier with an empty secret.
	ErrEmptySecret = errors.New("whopwebhook: empty signing secret")
	// ErrInvalidSecret is returned when a whsec_ secret cannot be base64-decoded.
	ErrInvalidSecret = errors.New("whopwebhook: invalid signing secret encoding")
	// ErrMissingHeaders is returned when any required Standard Webhooks header is absent.
	ErrMissingHeaders = errors.New("whopwebhook: missing required webhook headers")
	// ErrInvalidTimestamp is returned when webhook-timestamp is not a valid Unix timestamp.
	ErrInvalidTimestamp = errors.New("whopwebhook: invalid webhook-timestamp header")
	// ErrTimestampOutOfWindow is returned when webhook-timestamp is outside the allowed tolerance.
	ErrTimestampOutOfWindow = errors.New("whopwebhook: timestamp outside tolerance window")
	// ErrInvalidSignature is returned when no v1 signature matches the computed HMAC.
	ErrInvalidSignature = errors.New("whopwebhook: invalid webhook signature")
	// ErrBodyTooLarge is returned when an incoming HTTP body exceeds the configured limit.
	ErrBodyTooLarge = errors.New("whopwebhook: request body exceeds size limit")
)
