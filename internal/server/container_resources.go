package server

import (
	"net/http"
)

func (s *Server) createNetwork(r *http.Request) (int, any, error) {
	in, err := parseResource(r)
	if err != nil {
		return 0, nil, err
	}
	if err := s.stacks().CreateNetwork(in); err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, map[string]any{"ok": true}, nil
}

func (s *Server) deleteNetwork(r *http.Request) (int, any, error) {
	in, err := parseResource(r)
	if err != nil {
		return 0, nil, err
	}
	if err := s.stacks().DeleteNetwork(in); err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"ok": true}, nil
}

func (s *Server) createVolume(r *http.Request) (int, any, error) {
	in, err := parseResource(r)
	if err != nil {
		return 0, nil, err
	}
	if err := s.stacks().CreateVolume(in); err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, map[string]any{"ok": true}, nil
}

func (s *Server) deleteVolume(r *http.Request) (int, any, error) {
	in, err := parseResource(r)
	if err != nil {
		return 0, nil, err
	}
	if err := s.stacks().DeleteVolume(in); err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"ok": true}, nil
}

func (s *Server) deleteImage(r *http.Request) (int, any, error) {
	in, err := parseResource(r)
	if err != nil {
		return 0, nil, err
	}
	if err := s.stacks().DeleteImage(in); err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"ok": true}, nil
}

func (s *Server) pruneImages(r *http.Request) (int, any, error) {
	in, err := parseResource(r)
	if err != nil {
		return 0, nil, err
	}
	result, err := s.stacks().PruneImages(in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, result, nil
}

func (s *Server) containerAction(r *http.Request) (int, any, error) {
	in, err := parseResource(r)
	if err != nil {
		return 0, nil, err
	}
	if err := s.stacks().ContainerAction(in); err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"ok": true}, nil
}

func (s *Server) containerLogs(r *http.Request) (int, any, error) {
	logs, err := s.stacks().ContainerLogs(parseContainerLogs(r))
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"logs": logs}, nil
}
