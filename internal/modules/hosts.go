package modules

import (
	"sync"

	"metronome/internal/store"
)

// selectHosts returns every host, or just hostID when one is given.
func selectHosts(st *store.Store, hostID string) []store.Host {
	hosts := st.ListHosts()
	if hostID == "" {
		return hosts
	}
	out := make([]store.Host, 0, 1)
	for _, h := range hosts {
		if h.ID == hostID {
			out = append(out, h)
		}
	}
	return out
}

// hostsInGroup returns the hosts whose GroupName matches group.
func hostsInGroup(st *store.Store, group string) []store.Host {
	out := []store.Host{}
	for _, h := range st.ListHosts() {
		if h.GroupName == group {
			out = append(out, h)
		}
	}
	return out
}

// scanHosts runs fn for each host with bounded concurrency and keeps results in
// input order.
func scanHosts[T any](hosts []store.Host, limit int, fn func(store.Host) T) []T {
	return mapConcurrent(hosts, limit, fn)
}

// mapConcurrent runs fn for each item with bounded concurrency and keeps
// results in input order.
func mapConcurrent[T any, R any](items []T, limit int, fn func(T) R) []R {
	if limit < 1 {
		limit = 1
	}
	results := make([]R, len(items))
	var wg sync.WaitGroup
	sem := make(chan struct{}, limit)
	for i, item := range items {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, item T) {
			defer wg.Done()
			defer func() { <-sem }()
			results[i] = fn(item)
		}(i, item)
	}
	wg.Wait()
	return results
}
