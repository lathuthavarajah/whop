package applier

import (
	"fmt"

	"github.com/lathuthavarajah/whop/internal/ledger"
)

// TransitionAction describes how the state machine handles a decoded event.
type TransitionAction int

const (
	ActionIgnore TransitionAction = iota
	ActionStateOnly
	ActionPostEntry
	ActionDisputeAlert
)

// Transition is the evaluated state-machine output for a single DecodedEvent.
type Transition struct {
	Action       TransitionAction
	NextStatus   string
	RequiresPaid bool // true for child events that must wait until parent payment.succeeded commits
	Entry        ledger.EntryRequest
}

// EvaluateTransition maps a decoded Whop event to its accounting transition.
func EvaluateTransition(ev DecodedEvent, src ledger.Source) (Transition, error) {
	meta := map[string]any{
		"event_type": ev.EventType,
		"status":     ev.Status,
	}

	switch ev.EventType {
	case "payment.pending", "payment.requires_action", "payment.failed":
		_, status, _ := cutDot(ev.EventType)
		return Transition{
			Action:     ActionStateOnly,
			NextStatus: status,
		}, nil

	case "payment.succeeded":
		entry, err := ledger.PaymentSucceededEntry(ledger.PaymentSucceededParams{
			PaymentID:  ev.EntityID,
			Gross:      ev.Amount,
			Fee:        ev.Fee,
			Source:     src,
			WebhookID:  ev.WebhookID,
			OccurredAt: ev.OccurredAt,
			Metadata:   meta,
		})
		if err != nil {
			return Transition{}, err
		}
		return Transition{
			Action:     ActionPostEntry,
			NextStatus: "succeeded",
			Entry:      entry,
		}, nil

	case "refund.created":
		entry, err := ledger.RefundCreatedEntry(ledger.RefundCreatedParams{
			RefundID:   ev.EntityID,
			PaymentID:  ev.PaymentID,
			Amount:     ev.Amount,
			Source:     src,
			WebhookID:  ev.WebhookID,
			OccurredAt: ev.OccurredAt,
			Metadata:   meta,
		})
		if err != nil {
			return Transition{}, err
		}
		return Transition{
			Action:       ActionPostEntry,
			NextStatus:   "refunded",
			RequiresPaid: true,
			Entry:        entry,
		}, nil

	case "refund.updated":
		return Transition{
			Action:     ActionStateOnly,
			NextStatus: nonEmpty(ev.Status, "updated"),
		}, nil

	case "dispute_alert.created":
		return Transition{
			Action:     ActionDisputeAlert,
			NextStatus: "alerted",
		}, nil

	case "dispute.created":
		entry, err := ledger.DisputeCreatedEntry(ledger.DisputeParams{
			DisputeID:  ev.EntityID,
			PaymentID:  ev.PaymentID,
			Amount:     ev.Amount,
			Source:     src,
			WebhookID:  ev.WebhookID,
			OccurredAt: ev.OccurredAt,
			Metadata:   meta,
		})
		if err != nil {
			return Transition{}, err
		}
		return Transition{
			Action:       ActionPostEntry,
			NextStatus:   nonEmpty(ev.Status, "needs_response"),
			RequiresPaid: true,
			Entry:        entry,
		}, nil

	case "dispute.updated":
		switch ev.Status {
		case "won":
			entry, err := ledger.DisputeWonEntry(ledger.DisputeParams{
				DisputeID:  ev.EntityID,
				PaymentID:  ev.PaymentID,
				Amount:     ev.Amount,
				Source:     src,
				WebhookID:  ev.WebhookID,
				OccurredAt: ev.OccurredAt,
				Metadata:   meta,
			})
			if err != nil {
				return Transition{}, err
			}
			return Transition{
				Action:       ActionPostEntry,
				NextStatus:   "won",
				RequiresPaid: true,
				Entry:        entry,
			}, nil
		case "lost":
			entry, err := ledger.DisputeLostEntry(ledger.DisputeParams{
				DisputeID:  ev.EntityID,
				PaymentID:  ev.PaymentID,
				Amount:     ev.Amount,
				DisputeFee: ev.Fee,
				Source:     src,
				WebhookID:  ev.WebhookID,
				OccurredAt: ev.OccurredAt,
				Metadata:   meta,
			})
			if err != nil {
				return Transition{}, err
			}
			return Transition{
				Action:       ActionPostEntry,
				NextStatus:   "lost",
				RequiresPaid: true,
				Entry:        entry,
			}, nil
		default:
			return Transition{
				Action:     ActionStateOnly,
				NextStatus: nonEmpty(ev.Status, "under_review"),
			}, nil
		}

	case "payout.requested", "payout.in_review":
		_, status, _ := cutDot(ev.EventType)
		return Transition{
			Action:     ActionStateOnly,
			NextStatus: status,
		}, nil

	case "payout.paid":
		entry, err := ledger.PayoutPaidEntry(ledger.PayoutParams{
			PayoutID:   ev.EntityID,
			Amount:     ev.Amount,
			Source:     src,
			WebhookID:  ev.WebhookID,
			OccurredAt: ev.OccurredAt,
			Metadata:   meta,
		})
		if err != nil {
			return Transition{}, err
		}
		return Transition{
			Action:     ActionPostEntry,
			NextStatus: "paid",
			Entry:      entry,
		}, nil

	case "payout.reversed":
		entry, err := ledger.PayoutReversedEntry(ledger.PayoutParams{
			PayoutID:   ev.EntityID,
			Amount:     ev.Amount,
			Source:     src,
			WebhookID:  ev.WebhookID,
			OccurredAt: ev.OccurredAt,
			Metadata:   meta,
		})
		if err != nil {
			return Transition{}, err
		}
		return Transition{
			Action:     ActionPostEntry,
			NextStatus: "reversed",
			Entry:      entry,
		}, nil

	case "transfer.completed":
		entry, err := ledger.TransferCompletedEntry(ledger.TransferParams{
			TransferID: ev.EntityID,
			Amount:     ev.Amount,
			Inbound:    ev.Inbound,
			Source:     src,
			WebhookID:  ev.WebhookID,
			OccurredAt: ev.OccurredAt,
			Metadata:   meta,
		})
		if err != nil {
			return Transition{}, err
		}
		return Transition{
			Action:     ActionPostEntry,
			NextStatus: "completed",
			Entry:      entry,
		}, nil

	case "transfer.failed":
		return Transition{
			Action:     ActionStateOnly,
			NextStatus: "failed",
		}, nil

	default:
		return Transition{Action: ActionIgnore}, nil
	}
}

func cutDot(s string) (string, string, bool) {
	for i := 0; i < len(s); i++ {
		if s[i] == '.' {
			return s[:i], s[i+1:], true
		}
	}
	return s, "", false
}

func nonEmpty(v, fallback string) string {
	if v != "" {
		return v
	}
	return fallback
}

// ParentMissingError signals that a child event arrived before its parent payment.
type ParentMissingError struct {
	ParentID string
}

func (e ParentMissingError) Error() string {
	return fmt.Sprintf("applier: parent payment %s not yet succeeded", e.ParentID)
}
