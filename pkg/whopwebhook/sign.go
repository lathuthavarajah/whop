package whopwebhook

import (
	"encoding/base64"
	"net/http"
	"strconv"
	"time"
)

// Sign produces a Standard Webhooks "v1,<base64>" signature header value for
// rawBody using the verifier's primary signing key.
func (v *Verifier) Sign(msgID string, timestamp time.Time, rawBody []byte) string {
	tsStr := strconv.FormatInt(timestamp.Unix(), 10)
	digest := computeSignature(v.keys[0], msgID, tsStr, rawBody)
	return "v1," + base64.StdEncoding.EncodeToString(digest)
}

// SignHeaders constructs the complete set of Standard Webhooks headers
// (webhook-id, webhook-timestamp, webhook-signature) for rawBody.
func (v *Verifier) SignHeaders(msgID string, timestamp time.Time, rawBody []byte) http.Header {
	h := make(http.Header, 3)
	h.Set(HeaderID, msgID)
	h.Set(HeaderTimestamp, strconv.FormatInt(timestamp.Unix(), 10))
	h.Set(HeaderSignature, v.Sign(msgID, timestamp, rawBody))
	return h
}
