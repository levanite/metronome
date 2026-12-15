package server

import (
	"net/http"
	"strconv"

	"metronome/internal/apperr"
	"metronome/internal/capabilities"
	"metronome/internal/modules"
	"metronome/internal/operations"
)

func (s *Server) health(*http.Request) (int, any, error) {
	return http.StatusOK, map[string]any{
		"status":      "ok",
		"name":        "metronome",
		"version":     s.opts.Version,
		"maintenance": s.MaintenanceActive(),
	}, nil
}

func (s *Server) capabilities(*http.Request) (int, any, error) {
	tools := make(map[string]bool, len(capabilities.Tools))
	for _, tool := range capabilities.Tools {
		tools[tool] = s.opts.Caps[tool]
	}
	return http.StatusOK, map[string]any{"tools": tools}, nil
}

func (s *Server) audit(r *http.Request) (int, any, error) {
	limit := 100
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 500 {
		limit = 500
	}
	return http.StatusOK, map[string]any{"entries": s.opts.Store.ListAudit(limit)}, nil
}

// --- modules -------------------------------------------------------------

func (s *Server) listModules(*http.Request) (int, any, error) {
	return http.StatusOK, map[string]any{"modules": s.opts.Registry.List()}, nil
}

// --- config --------------------------------------------------------------

// getConfig returns the composed declarative config: hosts, public key metadata,
// module config, schemaVersion, and revision. Secrets and runtime state live
// elsewhere.
func (s *Server) getConfig(*http.Request) (int, any, error) {
	return http.StatusOK, s.opts.Store.Document(), nil
}

// putConfig replaces the declarative config. It is only accepted in maintenance
// mode; the body is the composed document (see Store.Document), not the split
// files.
func (s *Server) putConfig(r *http.Request) (int, any, error) {
	if !s.MaintenanceActive() {
		return 0, nil, apperr.New(423, "enter maintenance mode to edit the config")
	}
	body, err := readConfigBody(r)
	if err != nil {
		return 0, nil, err
	}
	updated, err := s.configDoc().Apply(body)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, updated, nil
}

// getConfigFiles returns the editable declarative files (hosts.json, keys.json,
// modules/*.json) and the current revision.
func (s *Server) getConfigFiles(*http.Request) (int, any, error) {
	return http.StatusOK, s.configDoc().Files(), nil
}

// putConfigFiles replaces the editable files. It composes them into one document
// and applies it atomically, so per-file editing cannot half-save the config.
func (s *Server) putConfigFiles(r *http.Request) (int, any, error) {
	if !s.MaintenanceActive() {
		return 0, nil, apperr.New(423, "enter maintenance mode to edit the config")
	}
	revision, files, err := parseConfigFiles(r)
	if err != nil {
		return 0, nil, err
	}
	if _, err := s.configDoc().SaveFiles(revision, files); err != nil {
		return 0, nil, err
	}
	return http.StatusOK, s.configDoc().Files(), nil
}

// moduleState returns the background collector's cached snapshot for a module.
func (s *Server) moduleState(r *http.Request) (int, any, error) {
	id := r.PathValue("moduleId")
	if _, ok := s.opts.Registry.Get(id); !ok {
		return 0, nil, apperr.New(404, "module not found")
	}
	resp := map[string]any{
		"moduleId":  id,
		"data":      nil,
		"updatedAt": nil,
		"running":   false,
		"error":     "",
	}
	if s.opts.Collector != nil {
		e := s.opts.Collector.Snapshot(id)
		resp["data"] = e.Data
		resp["running"] = e.Running
		resp["error"] = e.Error
		if !e.UpdatedAt.IsZero() {
			resp["updatedAt"] = e.UpdatedAt
		}
	}
	return http.StatusOK, resp, nil
}

// listOperations returns running work and a short finished history. The client
// uses it to reattach after a reload instead of assuming a local state.
func (s *Server) listOperations(r *http.Request) (int, any, error) {
	runningOnly := r.URL.Query().Get("running") == "1"
	return http.StatusOK, map[string]any{"operations": s.ops.List(runningOnly)}, nil
}

func (s *Server) getOperation(r *http.Request) (int, any, error) {
	op, ok := s.ops.Get(r.PathValue("id"))
	if !ok {
		return 0, nil, apperr.New(404, "operation not found")
	}
	return http.StatusOK, map[string]any{"operation": op}, nil
}

func (s *Server) runAction(r *http.Request) (int, any, error) {
	moduleID := r.PathValue("moduleId")
	actionID := r.PathValue("actionId")

	var input map[string]any
	if err := decodeJSON(r, &input); err != nil {
		return 0, nil, err
	}

	// async=1 starts the action as a server-owned operation and returns at once.
	// The run is not tied to the request, so closing the tab does not stop it.
	if r.URL.Query().Get("async") == "1" {
		if err := s.opts.Registry.Check(moduleID, actionID); err != nil {
			return 0, nil, err
		}
		ctx := &modules.Context{Store: s.opts.Store, Vault: s.opts.Vault}
		handle := s.ops.Start(moduleID, actionID, func(report func(operations.Progress)) (any, error) {
			ctx.Report = func(p modules.Progress) {
				report(operations.Progress{Message: p.Message, Done: p.Done, Total: p.Total})
			}
			result, err := s.opts.Registry.Run(moduleID, actionID, ctx, input)
			if err != nil {
				return nil, err
			}
			s.afterAction(moduleID, actionID, result)
			return result, nil
		})
		return http.StatusAccepted, map[string]any{"operation": handle.Snapshot()}, nil
	}

	result, err := s.opts.Registry.Run(moduleID, actionID, &modules.Context{Store: s.opts.Store, Vault: s.opts.Vault}, input)
	if err != nil {
		return 0, nil, err
	}
	s.afterAction(moduleID, actionID, result)
	return http.StatusOK, map[string]any{"result": result}, nil
}

// afterAction keeps the cache and audit log consistent with a finished run,
// whether it was started synchronously or as a background operation.
func (s *Server) afterAction(moduleID, actionID string, result any) {
	if s.opts.Collector != nil {
		if s.opts.Collector.IsBackgroundAction(moduleID, actionID) {
			s.opts.Collector.Record(moduleID, result)
		} else if s.opts.Collector.Has(moduleID) && !s.opts.Registry.IsReadOnlyAction(moduleID, actionID) {
			// A mutating action (e.g. apply) invalidates cached discovery; refresh
			// it in the background. Read-only checks do not.
			s.opts.Collector.Refresh(moduleID)
		}
	}
	_ = s.opts.Store.Audit("module.action", moduleID+"/"+actionID, "", "system")
}
