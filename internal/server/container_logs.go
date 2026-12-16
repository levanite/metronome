package server

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"metronome/internal/stacks"
)

const (
	logStreamHeartbeat = 15 * time.Second
	logStreamWriteWait = 30 * time.Second
)

func (s *Server) handleContainerLogs(w http.ResponseWriter, r *http.Request) {
	in := parseContainerLogs(r)
	if r.URL.Query().Get("follow") == "1" {
		s.streamContainerLogs(w, r, in)
		return
	}
	logs, err := s.stacks().ContainerLogs(in)
	if err != nil {
		writeAPIError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": logs})
}

// streamContainerLogs follows a container's logs and writes one JSON object per
// line. The first line is a streaming marker, then a ready line once the daemon
// connection is open, decoded text chunks, heartbeats while idle, and a final
// done or error line.
func (s *Server) streamContainerLogs(w http.ResponseWriter, r *http.Request, in stacks.ContainerLogsInput) {
	rc := http.NewResponseController(w)
	wrote := false
	writeLine := func(v any) error {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if !wrote {
			w.Header().Set("content-type", "application/x-ndjson; charset=utf-8")
			w.Header().Set("cache-control", "no-cache, no-store")
			w.Header().Set("x-accel-buffering", "no")
			w.WriteHeader(http.StatusOK)
			wrote = true
		}
		_ = rc.SetWriteDeadline(time.Now().Add(logStreamWriteWait))
		if _, err := w.Write(append(data, '\n')); err != nil {
			return err
		}
		return rc.Flush()
	}
	if err := writeLine(map[string]any{"streaming": true}); err != nil {
		return
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	chunks := make(chan string, 16)
	ready := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- s.stacks().StreamContainerLogs(ctx, in, func() {
			select {
			case ready <- struct{}{}:
			default:
			}
		}, func(chunk string) error {
			if chunk == "" {
				return nil
			}
			select {
			case chunks <- chunk:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()

	ticker := time.NewTicker(logStreamHeartbeat)
	defer ticker.Stop()
	for {
		select {
		case <-ready:
			if err := writeLine(map[string]any{"ready": true}); err != nil {
				return
			}
		case chunk := <-chunks:
			if err := writeLine(map[string]any{"text": chunk}); err != nil {
				return
			}
		case err := <-done:
			for {
				select {
				case chunk := <-chunks:
					if err := writeLine(map[string]any{"text": chunk}); err != nil {
						return
					}
				default:
					if err != nil {
						if r.Context().Err() != nil {
							return
						}
						_ = writeLine(map[string]any{"error": err.Error()})
						return
					}
					_ = writeLine(map[string]any{"done": true})
					return
				}
			}
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if err := writeLine(map[string]any{"heartbeat": true}); err != nil {
				return
			}
		}
	}
}
