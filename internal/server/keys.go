package server

import (
	"net/http"

	"metronome/internal/apperr"
)

// --- secrets (SSH keys) --------------------------------------------------

func (s *Server) listKeys(*http.Request) (int, any, error) {
	return http.StatusOK, map[string]any{"keys": s.opts.Store.ListKeys()}, nil
}

func (s *Server) createKey(r *http.Request) (int, any, error) {
	in, err := parseKeyCreate(r)
	if err != nil {
		return 0, nil, err
	}
	key, err := s.fleet().CreateKey(in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, key, nil
}

func (s *Server) updateKey(r *http.Request) (int, any, error) {
	id := r.PathValue("id")
	if _, ok := s.opts.Store.GetKey(id); !ok {
		return 0, nil, apperr.New(404, "key not found")
	}
	name, err := parseKeyRename(r)
	if err != nil {
		return 0, nil, err
	}
	key, err := s.fleet().RenameKey(id, name)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, key, nil
}

func (s *Server) deleteKey(r *http.Request) (int, any, error) {
	force := r.URL.Query().Get("force") == "1"
	result, err := s.fleet().DeleteKey(r.PathValue("id"), force)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, result, nil
}
