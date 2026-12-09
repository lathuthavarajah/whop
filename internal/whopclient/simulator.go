package whopclient

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Simulator is a thread-safe in-memory implementation of Client mirroring Whop's
// upstream API state. It powers deterministic property tests, local dev without
// credentials, and the live Chaos Sandbox Lab.
type Simulator struct {
	mu        sync.RWMutex
	payments  map[string]Payment
	refunds   map[string]Refund
	disputes  map[string]Dispute
	payouts   map[string]Payout
	transfers map[string]Transfer
}

// NewSimulator constructs an empty Simulator.
func NewSimulator() *Simulator {
	return &Simulator{
		payments:  make(map[string]Payment),
		refunds:   make(map[string]Refund),
		disputes:  make(map[string]Dispute),
		payouts:   make(map[string]Payout),
		transfers: make(map[string]Transfer),
	}
}

// Reset clears all simulated upstream state.
func (s *Simulator) Reset() {
	s.mu.Lock()
	s.payments = make(map[string]Payment)
	s.refunds = make(map[string]Refund)
	s.disputes = make(map[string]Dispute)
	s.payouts = make(map[string]Payout)
	s.transfers = make(map[string]Transfer)
	s.mu.Unlock()
}

func (s *Simulator) UpsertPayment(p Payment) {
	s.mu.Lock()
	s.payments[p.ID] = p
	s.mu.Unlock()
}

func (s *Simulator) UpsertRefund(r Refund) {
	s.mu.Lock()
	s.refunds[r.ID] = r
	s.mu.Unlock()
}

func (s *Simulator) UpsertDispute(d Dispute) {
	s.mu.Lock()
	s.disputes[d.ID] = d
	s.mu.Unlock()
}

func (s *Simulator) UpsertPayout(p Payout) {
	s.mu.Lock()
	s.payouts[p.ID] = p
	s.mu.Unlock()
}

func (s *Simulator) UpsertTransfer(tr Transfer) {
	s.mu.Lock()
	s.transfers[tr.ID] = tr
	s.mu.Unlock()
}

func (s *Simulator) ListPayments(_ context.Context, since time.Time) ([]Payment, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Payment, 0, len(s.payments))
	for _, p := range s.payments {
		if !since.IsZero() && !p.CreatedAt.IsZero() && p.CreatedAt.Before(since) {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

func (s *Simulator) GetPayment(_ context.Context, paymentID string) (Payment, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.payments[paymentID]
	if !ok {
		return Payment{}, &APIError{StatusCode: 404, Type: "not_found", Message: fmt.Sprintf("payment %s not found", paymentID)}
	}
	return p, nil
}

func (s *Simulator) ListRefunds(_ context.Context, since time.Time) ([]Refund, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Refund, 0, len(s.refunds))
	for _, r := range s.refunds {
		if !since.IsZero() && !r.CreatedAt.IsZero() && r.CreatedAt.Before(since) {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

func (s *Simulator) ListDisputes(_ context.Context, since time.Time) ([]Dispute, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Dispute, 0, len(s.disputes))
	for _, d := range s.disputes {
		if !since.IsZero() && !d.CreatedAt.IsZero() && d.CreatedAt.Before(since) {
			continue
		}
		out = append(out, d)
	}
	return out, nil
}

func (s *Simulator) ListPayouts(_ context.Context, since time.Time) ([]Payout, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Payout, 0, len(s.payouts))
	for _, p := range s.payouts {
		if !since.IsZero() && !p.CreatedAt.IsZero() && p.CreatedAt.Before(since) {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

func (s *Simulator) ListTransfers(_ context.Context, since time.Time) ([]Transfer, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Transfer, 0, len(s.transfers))
	for _, tr := range s.transfers {
		if !since.IsZero() && !tr.CreatedAt.IsZero() && tr.CreatedAt.Before(since) {
			continue
		}
		out = append(out, tr)
	}
	return out, nil
}
