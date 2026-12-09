package applier

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/lathuthavarajah/whop/internal/money"
)

// DecodedEvent is the normalized, float-free representation of a Whop webhook
// payload ready for the applier state machine.
type DecodedEvent struct {
	WebhookID  string
	EventType  string
	EntityType string
	EntityID   string
	PaymentID  string
	Status     string
	Amount     money.Amount
	Fee        money.Amount
	Inbound    bool
	OccurredAt time.Time
}

type rawEnvelope struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Timestamp string          `json:"timestamp"`
	Data      json.RawMessage `json:"data"`
}

type rawData struct {
	ID        string        `json:"id"`
	PaymentID string        `json:"payment_id"`
	Status    string        `json:"status"`
	Amount    money.Decimal `json:"amount"`
	Fee       money.Decimal `json:"fee"`
	Currency  string        `json:"currency"`
	Direction string        `json:"direction"`
	CreatedAt int64         `json:"created_at"`
}

// DecodeWebhook parses a raw Whop webhook JSON body into a DecodedEvent using
// exact decimal string parsing (zero float64).
func DecodeWebhook(webhookID string, fallbackTS time.Time, payload []byte) (DecodedEvent, error) {
	var env rawEnvelope
	if err := json.Unmarshal(payload, &env); err != nil {
		return DecodedEvent{}, fmt.Errorf("applier: unmarshal webhook envelope: %w", err)
	}
	if env.Type == "" {
		return DecodedEvent{}, fmt.Errorf("applier: missing event type")
	}

	var data rawData
	if len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, &data); err != nil {
			return DecodedEvent{}, fmt.Errorf("applier: unmarshal webhook data: %w", err)
		}
	}

	occurred := fallbackTS.UTC()
	if env.Timestamp != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, env.Timestamp); err == nil {
			occurred = parsed.UTC()
		}
	} else if data.CreatedAt > 0 {
		occurred = time.Unix(data.CreatedAt, 0).UTC()
	}

	curr := data.Currency
	if curr == "" {
		curr = "USD"
	}
	normCurr, err := money.NormalizeCurrency(curr)
	if err != nil {
		return DecodedEvent{}, fmt.Errorf("applier: invalid currency %q: %w", curr, err)
	}

	var amt money.Amount
	if !data.Amount.IsEmpty() {
		amt, err = data.Amount.ToAmount(normCurr)
		if err != nil {
			return DecodedEvent{}, fmt.Errorf("applier: parse amount %q: %w", data.Amount.String(), err)
		}
	} else {
		amt = money.Amount{Minor: 0, Currency: normCurr}
	}

	fee := money.Amount{Minor: 0, Currency: normCurr}
	if !data.Fee.IsEmpty() {
		fee, err = data.Fee.ToAmount(normCurr)
		if err != nil {
			return DecodedEvent{}, fmt.Errorf("applier: parse fee %q: %w", data.Fee.String(), err)
		}
	}

	entityType := entityTypeFromEvent(env.Type)
	paymentID := data.PaymentID
	if entityType == "payment" && paymentID == "" {
		paymentID = data.ID
	}

	return DecodedEvent{
		WebhookID:  webhookID,
		EventType:  env.Type,
		EntityType: entityType,
		EntityID:   data.ID,
		PaymentID:  paymentID,
		Status:     strings.ToLower(strings.TrimSpace(data.Status)),
		Amount:     amt,
		Fee:        fee,
		Inbound:    strings.EqualFold(data.Direction, "inbound"),
		OccurredAt: occurred,
	}, nil
}

func entityTypeFromEvent(eventType string) string {
	prefix, _, ok := strings.Cut(eventType, ".")
	if !ok {
		return eventType
	}
	if prefix == "dispute_alert" {
		return "dispute_alert"
	}
	return prefix
}
