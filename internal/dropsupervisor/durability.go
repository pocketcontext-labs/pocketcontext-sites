//go:build linux && sites_drop

package dropsupervisor

import (
	"context"
	"net/http"
	"sync"
)

// A round starts after every commit whose caller joined it. Callers arriving
// during syncfs must wait for a later round, even when the first one succeeds.
type syncRound struct {
	done chan struct{}
	err  error
}

type volumeBarrier struct {
	flush   func() error
	mu      sync.Mutex
	pending *syncRound
	running bool
}

func (b *volumeBarrier) wait(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	if b.pending == nil {
		b.pending = &syncRound{done: make(chan struct{})}
	}
	round := b.pending
	if !b.running {
		b.running = true
		go b.run()
	}
	b.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-round.done:
		return round.err
	}
}

func (b *volumeBarrier) run() {
	for {
		b.mu.Lock()
		round := b.pending
		b.pending = nil
		if round == nil {
			b.running = false
			b.mu.Unlock()
			return
		}
		b.mu.Unlock()
		round.err = b.flush()
		close(round.done)
	}
}

func proxyError(w http.ResponseWriter, r *http.Request, _ error) {
	if r.Context().Err() != nil {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, "Bad Gateway", http.StatusBadGateway)
}
