package chaos

import (
	"bytes"
	"io"
	"math/rand"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// ProxyConfig configures an HTTP fault-injecting reverse proxy that sits in front
// of any webhook receiver to drop, duplicate, or delay deliveries.
type ProxyConfig struct {
	TargetURL      string
	DropRate       float64       // 0.0 to 1.0 probability of silently dropping delivery
	DuplicateCount int           // total deliveries when not dropped (default 1; e.g. 5 = 5x)
	MaxDelay       time.Duration // optional random delivery jitter
	Seed           int64
}

// Proxy is an http.Handler forwarding signed webhook requests with configurable faults.
type Proxy struct {
	cfg       ProxyConfig
	client    *http.Client
	mu        sync.Mutex
	rng       *rand.Rand
	Forwarded atomic.Int64
	Dropped   atomic.Int64
	Duplicated atomic.Int64
}

// NewProxy creates a chaos Proxy forwarding to cfg.TargetURL.
func NewProxy(cfg ProxyConfig) *Proxy {
	if cfg.DuplicateCount <= 0 {
		cfg.DuplicateCount = 1
	}
	seed := cfg.Seed
	if seed == 0 {
		seed = time.Now().UnixNano()
	}
	return &Proxy{
		cfg:    cfg,
		client: &http.Client{Timeout: 10 * time.Second},
		rng:    rand.New(rand.NewSource(seed)),
	}
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		http.Error(w, "read body failed", http.StatusBadRequest)
		return
	}

	p.mu.Lock()
	roll := p.rng.Float64()
	var delay time.Duration
	if p.cfg.MaxDelay > 0 {
		delay = time.Duration(p.rng.Int63n(int64(p.cfg.MaxDelay)))
	}
	p.mu.Unlock()

	if roll < p.cfg.DropRate {
		p.Dropped.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"chaos":"dropped"}`))
		return
	}

	if delay > 0 {
		time.Sleep(delay)
	}

	lastStatus := http.StatusOK
	for i := 0; i < p.cfg.DuplicateCount; i++ {
		req, err := http.NewRequestWithContext(r.Context(), r.Method, p.cfg.TargetURL, bytes.NewReader(body))
		if err != nil {
			http.Error(w, "build upstream request failed", http.StatusInternalServerError)
			return
		}
		for k, vs := range r.Header {
			for _, v := range vs {
				req.Header.Add(k, v)
			}
		}
		resp, err := p.client.Do(req)
		if err != nil {
			http.Error(w, "upstream failed", http.StatusBadGateway)
			return
		}
		lastStatus = resp.StatusCode
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()

		p.Forwarded.Add(1)
		if i > 0 {
			p.Duplicated.Add(1)
		}
	}

	w.WriteHeader(lastStatus)
	_, _ = w.Write([]byte(`{"chaos":"forwarded"}`))
}
