package server

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"time"

	"metronome/internal/apperr"
)

type maintenanceFlag struct {
	Active bool `json:"active"`
}

// readMaintenanceFlag fails closed: any existing flag means maintenance unless
// it was removed. A stale or manually edited file must not silently resume
// writers on restart.
func readMaintenanceFlag(path string) bool {
	if path == "" {
		return false
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err != nil {
		log.Printf("maintenance flag: %v; treating maintenance as active", err)
		return true
	}
	var f maintenanceFlag
	if err := json.Unmarshal(data, &f); err != nil {
		log.Printf("maintenance flag is invalid; treating it as active")
		return true
	}
	if !f.Active {
		log.Printf("maintenance flag is present but inactive; treating it as active (delete the file to resume)")
	}
	return true
}

func (s *Server) MaintenanceActive() bool {
	return s.maintenance.Load()
}

func (s *Server) writeMaintenanceFlag(active bool) error {
	if s.opts.MaintenancePath == "" {
		return nil
	}
	if !active {
		if err := os.Remove(s.opts.MaintenancePath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.MarshalIndent(maintenanceFlag{Active: true}, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.opts.MaintenancePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.opts.MaintenancePath)
}

func (s *Server) getMaintenance(*http.Request) (int, any, error) {
	return http.StatusOK, map[string]any{"active": s.MaintenanceActive()}, nil
}

func (s *Server) setMaintenance(r *http.Request) (int, any, error) {
	var in struct {
		Active bool `json:"active"`
	}
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	// Serialize transitions so a failed enter cannot roll back a concurrent one.
	s.maintenanceMu.Lock()
	defer s.maintenanceMu.Unlock()
	if in.Active == s.MaintenanceActive() {
		return http.StatusOK, map[string]any{"active": in.Active}, nil
	}

	if in.Active {
		// Block new work first, then wait for actions already in flight.
		s.maintenance.Store(true)
		if s.opts.Registry != nil {
			s.opts.Registry.SetMaintenance(true)
			if err := s.opts.Registry.WaitIdle(30 * time.Second); err != nil {
				s.opts.Registry.SetMaintenance(false)
				s.maintenance.Store(false)
				return 0, nil, apperr.New(409, "module actions are still running; retry")
			}
		}
		if err := s.writeMaintenanceFlag(true); err != nil {
			if s.opts.Registry != nil {
				s.opts.Registry.SetMaintenance(false)
			}
			s.maintenance.Store(false)
			return 0, nil, apperr.New(500, "cannot write maintenance flag: %v", err)
		}
		_ = s.opts.Store.Audit("maintenance.enter", "", "", "system")
		return http.StatusOK, map[string]any{"active": true}, nil
	}

	if err := s.writeMaintenanceFlag(false); err != nil {
		return 0, nil, apperr.New(500, "cannot clear maintenance flag: %v", err)
	}
	if s.opts.Registry != nil {
		s.opts.Registry.SetMaintenance(false)
	}
	s.maintenance.Store(false)
	if s.opts.Collector != nil {
		s.opts.Collector.RefreshAll()
	}
	_ = s.opts.Store.Audit("maintenance.leave", "", "", "system")
	return http.StatusOK, map[string]any{"active": false}, nil
}

// maintenanceAllowed permits reads plus the config editor and the maintenance
// switch itself. Everything else is a mutation or module action.
func maintenanceAllowed(r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	switch r.URL.Path {
	case "/api/config", "/api/config/files":
		return r.Method == http.MethodPut
	case "/api/maintenance":
		return true
	case "/api/export":
		return r.Method == http.MethodPost
	}
	return false
}
