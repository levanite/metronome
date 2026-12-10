package monitor

import (
	"context"
	"log"
	"time"

	"homelab/internal/store"
)

// ProbeFunc checks a single host and records the result.
type ProbeFunc func(ctx context.Context, hostID string) error

// Run checks every host immediately, then once per interval until ctx is
// canceled. Checks are sequential, so a slow host cannot overlap the next cycle.
// paused is checked before each host; leaving maintenance resumes on the next tick.
func Run(ctx context.Context, st *store.Store, probe ProbeFunc, interval time.Duration, paused func() bool) {
	if interval <= 0 {
		interval = 3 * time.Minute
	}

	checkAll := func() {
		if paused != nil && paused() {
			return
		}
		for _, host := range st.ListHosts() {
			if paused != nil && paused() {
				return
			}
			if err := probe(ctx, host.ID); err != nil {
				log.Printf("monitor: check %q: %v", host.Name, err)
			}
			if ctx.Err() != nil {
				return
			}
		}
	}

	checkAll()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			checkAll()
		}
	}
}
