package whopclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestHTTPClientPaginationRetryAndVersionPin(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer apik_test" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Header.Get("Api-Version-Date") != DefaultAPIVersionDate {
			http.Error(w, "wrong version header", http.StatusBadRequest)
			return
		}

		switch r.URL.Path {
		case "/payments":
			n := calls.Add(1)
			if n == 1 {
				// Simulate transient 502 to test backoff retry.
				http.Error(w, `{"error":{"type":"bad_gateway","message":"retry me"}}`, http.StatusBadGateway)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("after") == "" {
				_, _ = w.Write([]byte(`{
					"data":[{"id":"pay_1","status":"succeeded","amount":19.99,"fee":0.88,"currency":"usd","created_at":1796666400}],
					"page_info":{"total_count":null,"end_cursor":"cur_1","has_next_page":true}
				}`))
				return
			}
			_, _ = w.Write([]byte(`{
				"data":[{"id":"pay_2","status":"succeeded","amount":50.0,"fee":1.75,"currency":"usd","created_at":1796666500}],
				"page_info":{"total_count":null,"end_cursor":null,"has_next_page":false}
			}`))
		case "/payouts":
			if r.URL.Query().Get("account_id") != "biz_123" {
				http.Error(w, `{"error":{"type":"bad_request","message":"account_id or user_id is required"}}`, http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"data":[{"id":"po_1","status":"paid","amount":48.25,"currency":"usd","created_at":1796667000}],
				"page_info":{"has_next_page":false}
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := NewHTTPClient(Config{
		APIKey:      "apik_test",
		AccountID:   "biz_123",
		BaseURL:     srv.URL,
		BaseBackoff: 5 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewHTTPClient: %v", err)
	}

	payments, err := client.ListPayments(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("ListPayments: %v", err)
	}
	if len(payments) != 2 {
		t.Fatalf("got %d payments, want 2", len(payments))
	}
	if payments[0].Amount.Minor != 1999 || payments[0].Fee.Minor != 88 {
		t.Fatalf("float trap on pay_1: %+v", payments[0])
	}
	if payments[1].Amount.Minor != 5000 || payments[1].Fee.Minor != 175 {
		t.Fatalf("unexpected pay_2: %+v", payments[1])
	}

	payouts, err := client.ListPayouts(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("ListPayouts: %v", err)
	}
	if len(payouts) != 1 || payouts[0].Amount.Minor != 4825 {
		t.Fatalf("unexpected payouts: %+v", payouts)
	}
}
