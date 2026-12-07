package whopwebhook

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestVerifyWhopRawSecretIndependentMAC(t *testing.T) {
	// Whop signing secrets use the literal "ws_..." UTF-8 bytes as the HMAC key
	// (NOT base64-decoded like generic whsec_ secrets).
	secret := "ws_9f8e7d6c5b4a3210fedcba9876543210"
	msgID := "msg_bQPHmO2eBnHYtWWuxAN9K3Xd"
	now := time.Unix(1770000000, 0)
	tsStr := strconv.FormatInt(now.Unix(), 10)
	body := []byte(`{"id":"msg_bQPHmO2eBnHYtWWuxAN9K3Xd","type":"payment.succeeded","data":{"id":"pay_123","amount":50.0}}`)

	// Compute expected HMAC independently from first principles.
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(msgID + "." + tsStr + "."))
	mac.Write(body)
	sigHeader := "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))

	v, err := New(secret, WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	h := http.Header{}
	h.Set(HeaderID, msgID)
	h.Set(HeaderTimestamp, tsStr)
	h.Set(HeaderSignature, sigHeader)

	env, err := v.VerifyEnvelope(body, h)
	if err != nil {
		t.Fatalf("VerifyEnvelope failed: %v", err)
	}
	if env.ID != msgID || env.Timestamp != now.Unix() {
		t.Fatalf("unexpected envelope: %+v", env)
	}

	// Changing a single byte of whitespace must fail verification.
	tampered := append(append([]byte(nil), body...), ' ')
	if err := v.Verify(tampered, h); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("tampered body err = %v, want ErrInvalidSignature", err)
	}
}

func TestVerifyWhsecBase64Secret(t *testing.T) {
	rawKey := []byte("0123456789abcdef0123456789abcdef")
	secret := "whsec_" + base64.StdEncoding.EncodeToString(rawKey)
	now := time.Unix(1770000100, 0)
	body := []byte(`{"type":"refund.created"}`)

	v, err := New(secret, WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("New(whsec) failed: %v", err)
	}

	headers := v.SignHeaders("msg_whsec_1", now, body)
	if err := v.Verify(body, headers); err != nil {
		t.Fatalf("Verify(whsec) failed: %v", err)
	}

	if _, err := New("whsec_!!!not-base64!!!"); !errors.Is(err, ErrInvalidSecret) {
		t.Fatalf("expected ErrInvalidSecret for invalid whsec_, got %v", err)
	}
	if _, err := New("   "); !errors.Is(err, ErrEmptySecret) {
		t.Fatalf("expected ErrEmptySecret, got %v", err)
	}
}

func TestKeyRotationAndMultiSignatureHeader(t *testing.T) {
	now := time.Unix(1770000200, 0)
	oldSecret := "ws_old_secret_value"
	newSecret := "ws_new_secret_value"
	body := []byte(`{"type":"dispute.created","data":{"id":"dsp_1"}}`)

	oldSigner, _ := New(oldSecret, WithClock(func() time.Time { return now }))
	newSigner, _ := New(newSecret, WithClock(func() time.Time { return now }))

	// Endpoint accepts new primary + old secondary secret during rotation.
	verifier, err := New(
		newSecret,
		WithAdditionalSecrets(oldSecret),
		WithClock(func() time.Time { return now }),
	)
	if err != nil {
		t.Fatalf("New with additional secret failed: %v", err)
	}

	// Signed by old key.
	hOld := oldSigner.SignHeaders("msg_rot_1", now, body)
	if err := verifier.Verify(body, hOld); err != nil {
		t.Fatalf("expected old key signature to verify during rotation: %v", err)
	}

	// Space-separated header with an unknown v2 token, a bogus v1 token, and a valid v1 token.
	hMulti := newSigner.SignHeaders("msg_rot_2", now, body)
	validSig := hMulti.Get(HeaderSignature)
	hMulti.Set(HeaderSignature, "v2,ignored v1,notvalidbase64=== v1,AAAA "+validSig)
	if err := verifier.Verify(body, hMulti); err != nil {
		t.Fatalf("expected multi-signature header to verify: %v", err)
	}
}

func TestTimestampToleranceWindow(t *testing.T) {
	now := time.Unix(1770001000, 0)
	v, err := New("ws_window_test", WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	body := []byte(`{"type":"payment.succeeded"}`)

	// Exactly at boundary (5m ago) passes.
	okHeaders := v.SignHeaders("msg_ok", now.Add(-5*time.Minute), body)
	if err := v.Verify(body, okHeaders); err != nil {
		t.Fatalf("5m boundary should pass, got %v", err)
	}

	// 5m01s old rejected.
	staleHeaders := v.SignHeaders("msg_stale", now.Add(-5*time.Minute-time.Second), body)
	if err := v.Verify(body, staleHeaders); !errors.Is(err, ErrTimestampOutOfWindow) {
		t.Fatalf("stale err = %v, want ErrTimestampOutOfWindow", err)
	}

	// 5m01s in future rejected.
	futureHeaders := v.SignHeaders("msg_future", now.Add(5*time.Minute+time.Second), body)
	if err := v.Verify(body, futureHeaders); !errors.Is(err, ErrTimestampOutOfWindow) {
		t.Fatalf("future err = %v, want ErrTimestampOutOfWindow", err)
	}

	// Missing headers rejected.
	if err := v.Verify(body, http.Header{}); !errors.Is(err, ErrMissingHeaders) {
		t.Fatalf("missing headers err = %v, want ErrMissingHeaders", err)
	}

	// Non-numeric timestamp rejected.
	badTS := v.SignHeaders("msg_badts", now, body)
	badTS.Set(HeaderTimestamp, "not-a-number")
	if err := v.Verify(body, badTS); !errors.Is(err, ErrInvalidTimestamp) {
		t.Fatalf("bad timestamp err = %v, want ErrInvalidTimestamp", err)
	}

	// Disabled tolerance accepts old payloads (useful for offline replay tests).
	noWindow, _ := New("ws_window_test", WithTolerance(0))
	if err := noWindow.Verify(body, staleHeaders); err != nil {
		t.Fatalf("disabled tolerance should pass stale payload, got %v", err)
	}
}

func TestMiddleware(t *testing.T) {
	now := time.Unix(1770002000, 0)
	v, _ := New("ws_middleware_secret", WithClock(func() time.Time { return now }))

	var gotBody []byte
	var gotEnv Envelope
	var gotOK bool
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotEnv, gotOK = EnvelopeFromContext(r.Context())
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	})

	handler := v.Middleware(128)(next)

	// Valid request restores body and populates context envelope.
	body := []byte(`{"id":"msg_mw_1","type":"payment.succeeded"}`)
	req := httptest.NewRequest(http.MethodPost, "/webhooks/whop", bytes.NewReader(body))
	req.Header = v.SignHeaders("msg_mw_1", now, body)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	if !gotOK || gotEnv.ID != "msg_mw_1" {
		t.Fatalf("unexpected context envelope: ok=%v env=%+v", gotOK, gotEnv)
	}
	if !bytes.Equal(gotBody, body) {
		t.Fatalf("restored body mismatch: got %q, want %q", gotBody, body)
	}

	// Oversized body returns 413 before reaching downstream handler.
	bigBody := bytes.Repeat([]byte("a"), 200)
	reqBig := httptest.NewRequest(http.MethodPost, "/webhooks/whop", bytes.NewReader(bigBody))
	reqBig.Header = v.SignHeaders("msg_mw_big", now, bigBody)
	rrBig := httptest.NewRecorder()
	handler.ServeHTTP(rrBig, reqBig)
	if rrBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized status = %d, want 413", rrBig.Code)
	}

	// Invalid signature returns 401.
	reqBad := httptest.NewRequest(http.MethodPost, "/webhooks/whop", bytes.NewReader(body))
	reqBad.Header = v.SignHeaders("msg_mw_bad", now, []byte("different"))
	rrBad := httptest.NewRecorder()
	handler.ServeHTTP(rrBad, reqBad)
	if rrBad.Code != http.StatusUnauthorized {
		t.Fatalf("bad sig status = %d, want 401", rrBad.Code)
	}
}

func FuzzVerifyNoPanic(f *testing.F) {
	f.Add("ws_fuzz_secret", "msg_1", "1770000000", "v1,AAAA", []byte(`{"ok":true}`))
	f.Add("whsec_c2VjcmV0", "msg_2", "bad", "v1,notbase64 v2,abc", []byte{})

	f.Fuzz(func(t *testing.T, secret, msgID, ts, sig string, body []byte) {
		v, err := New(secret, WithTolerance(0))
		if err != nil {
			return
		}
		h := http.Header{}
		h.Set(HeaderID, msgID)
		h.Set(HeaderTimestamp, ts)
		h.Set(HeaderSignature, sig)
		_ = v.Verify(body, h)
	})
}
