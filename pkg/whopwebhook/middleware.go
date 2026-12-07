package whopwebhook

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
)

type envelopeContextKey struct{}

// EnvelopeFromContext retrieves the verified Envelope stored by Middleware.
func EnvelopeFromContext(ctx context.Context) (Envelope, bool) {
	env, ok := ctx.Value(envelopeContextKey{}).(Envelope)
	return env, ok
}

// ReadAndVerifyRequest reads the raw request body (capped at maxBodyBytes;
// defaults to DefaultMaxBodyBytes when <= 0) and verifies the Standard Webhooks
// headers against it.
func (v *Verifier) ReadAndVerifyRequest(r *http.Request, maxBodyBytes int64) ([]byte, Envelope, error) {
	if maxBodyBytes <= 0 {
		maxBodyBytes = DefaultMaxBodyBytes
	}

	lr := io.LimitReader(r.Body, maxBodyBytes+1)
	rawBody, err := io.ReadAll(lr)
	if err != nil {
		return nil, Envelope{}, err
	}
	if int64(len(rawBody)) > maxBodyBytes {
		return nil, Envelope{}, ErrBodyTooLarge
	}

	env, err := v.VerifyEnvelope(rawBody, r.Header)
	if err != nil {
		return nil, Envelope{}, err
	}
	return rawBody, env, nil
}

// Middleware wraps next to verify Whop Standard Webhooks before invoking the
// downstream handler. On success, r.Body is restored to the verified raw bytes
// and the Envelope is attached to r.Context().
func (v *Verifier) Middleware(maxBodyBytes int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rawBody, env, err := v.ReadAndVerifyRequest(r, maxBodyBytes)
			if err != nil {
				switch {
				case errors.Is(err, ErrBodyTooLarge):
					http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
				case errors.Is(err, ErrMissingHeaders), errors.Is(err, ErrInvalidTimestamp):
					http.Error(w, "bad webhook headers", http.StatusBadRequest)
				default:
					http.Error(w, "invalid webhook signature", http.StatusUnauthorized)
				}
				return
			}

			r2 := r.Clone(context.WithValue(r.Context(), envelopeContextKey{}, env))
			r2.Body = io.NopCloser(bytes.NewReader(rawBody))
			r2.ContentLength = int64(len(rawBody))
			next.ServeHTTP(w, r2)
		})
	}
}
