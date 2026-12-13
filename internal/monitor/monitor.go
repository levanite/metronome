package monitor

import (
	"context"
	"log"
	"sync"
	"time"

	"metronome/internal/store"
)

const probeWorkers = 4

// ProbeFunc checks a single host and records the result.
type ProbeFunc func(ctx context.Context, hostID string) error

// Run checks every host immediately, then once per interval until ctx is
// canceled. A small worker pool keeps one hung host from delaying the fleet.
// paused is checked before each host; leaving maintenance resumes on the next tick.
func Run(ctx context.Context, st *store.Store, probe ProbeFunc, interval time.Duration, paused func() bool) {
	if interval <= 0 {
		interval = 3 * time.Minute
	}

	checkAll := func() {
		if paused != nil && paused() {
			return
		}
		sem := make(chan struct{}, probeWorkers)
		var wg sync.WaitGroup
		for _, host := range st.ListHosts() {
			if (paused != nil && paused()) || ctx.Err() != nil {
				break
			}
			wg.Add(1)
			sem <- struct{}{}
			go func(host store.Host) {
				defer wg.Done()
				defer func() { <-sem }()
				if (paused != nil && paused()) || ctx.Err() != nil {
					return
				}
				if err := probe(ctx, host.ID); err != nil {
					log.Printf("monitor: check %q: %v", host.Name, err)
				}
			}(host)
		}
		wg.Wait()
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
