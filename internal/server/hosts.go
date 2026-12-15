package server

import (
	"net/http"

	"metronome/internal/apperr"
	"metronome/internal/modules"
)

// --- hosts ---------------------------------------------------------------

func (s *Server) listHosts(*http.Request) (int, any, error) {
	return http.StatusOK, map[string]any{"hosts": s.opts.Store.ListHosts()}, nil
}

func (s *Server) createHost(r *http.Request) (int, any, error) {
	in, err := parseHostCreate(r)
	if err != nil {
		return 0, nil, err
	}
	host, err := s.fleet().CreateHost(in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, host, nil
}

func (s *Server) getHost(r *http.Request) (int, any, error) {
	host, ok := s.opts.Store.GetHost(r.PathValue("id"))
	if !ok {
		return 0, nil, apperr.New(404, "host not found")
	}
	return http.StatusOK, host, nil
}

func (s *Server) patchHost(r *http.Request) (int, any, error) {
	id := r.PathValue("id")
	if _, ok := s.opts.Store.GetHost(id); !ok {
		return 0, nil, apperr.New(404, "host not found")
	}
	in, err := parseHostPatch(r)
	if err != nil {
		return 0, nil, err
	}
	host, err := s.fleet().PatchHost(id, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, host, nil
}

func (s *Server) deleteHost(r *http.Request) (int, any, error) {
	if err := s.fleet().DeleteHost(r.PathValue("id")); err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"ok": true}, nil
}

func (s *Server) checkHost(r *http.Request) (int, any, error) {
	result, err := s.opts.Registry.Run("probe", "check",
		&modules.Context{Store: s.opts.Store, Vault: s.opts.Vault},
		map[string]any{"hostId": r.PathValue("id")},
	)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, result, nil
}

func (s *Server) testLogin(r *http.Request) (int, any, error) {
	result, err := s.fleet().TestLogin(r.PathValue("id"))
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, result, nil
}

func (s *Server) setCredentials(r *http.Request) (int, any, error) {
	in, err := parseCredentials(r)
	if err != nil {
		return 0, nil, err
	}
	host, err := s.fleet().SetCredentials(r.PathValue("id"), in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, host, nil
}

func (s *Server) rotateKey(r *http.Request) (int, any, error) {
	hostID := r.PathValue("id")
	unlock := s.hostLocks.lock(hostID)
	defer unlock()
	result, err := s.fleet().RotateKey(hostID)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, result, nil
}
