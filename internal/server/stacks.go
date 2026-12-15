package server

import (
	"net/http"
)

func (s *Server) listStacks(*http.Request) (int, any, error) {
	view, err := s.stacks().List()
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, view, nil
}

func (s *Server) createTemplate(r *http.Request) (int, any, error) {
	in, err := parseTemplateCreate(r)
	if err != nil {
		return 0, nil, err
	}
	view, err := s.stacks().CreateTemplate(in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, view, nil
}

func (s *Server) updateTemplate(r *http.Request) (int, any, error) {
	in, err := parseTemplateUpdate(r)
	if err != nil {
		return 0, nil, err
	}
	view, err := s.stacks().UpdateTemplate(r.PathValue("id"), in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, view, nil
}

func (s *Server) deleteTemplate(r *http.Request) (int, any, error) {
	if err := s.stacks().DeleteTemplate(r.PathValue("id")); err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"ok": true}, nil
}

func (s *Server) createEnv(r *http.Request) (int, any, error) {
	in, err := parseEnvCreate(r)
	if err != nil {
		return 0, nil, err
	}
	view, err := s.stacks().CreateEnv(in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, view, nil
}

func (s *Server) getEnv(r *http.Request) (int, any, error) {
	detail, err := s.stacks().GetEnv(r.PathValue("name"))
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, detail, nil
}

func (s *Server) updateEnv(r *http.Request) (int, any, error) {
	in, err := parseEnvUpdate(r)
	if err != nil {
		return 0, nil, err
	}
	view, err := s.stacks().UpdateEnv(r.PathValue("name"), in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, view, nil
}

func (s *Server) deleteEnv(r *http.Request) (int, any, error) {
	if err := s.stacks().DeleteEnv(r.PathValue("name")); err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"ok": true}, nil
}

func (s *Server) createDeployment(r *http.Request) (int, any, error) {
	in, err := parseDeploymentCreate(r)
	if err != nil {
		return 0, nil, err
	}
	view, err := s.stacks().CreateDeployment(in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, view, nil
}

func (s *Server) updateDeployment(r *http.Request) (int, any, error) {
	in, err := parseDeploymentUpdate(r)
	if err != nil {
		return 0, nil, err
	}
	view, err := s.stacks().UpdateDeployment(r.PathValue("id"), in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, view, nil
}

func (s *Server) deleteDeployment(r *http.Request) (int, any, error) {
	if err := s.stacks().DeleteDeployment(r.PathValue("id")); err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"ok": true}, nil
}
