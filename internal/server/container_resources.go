package server

import (
	"net/http"

	"metronome/internal/modules"
)

type resourceInput struct {
	HostID string `json:"hostId"`
	Name   string `json:"name"`
	ID     string `json:"id"`
	Driver string `json:"driver"`
}

func (s *Server) stackContext() *modules.Context {
	return &modules.Context{Store: s.opts.Store, Vault: s.opts.Vault}
}

func (s *Server) createNetwork(r *http.Request) (int, any, error) {
	var in resourceInput
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	if err := modules.CreateStackNetwork(s.stackContext(), in.HostID, in.Name, in.Driver); err != nil {
		return 0, nil, err
	}
	_ = s.opts.Store.Audit("container.network.create", in.Name, in.HostID, "system")
	return http.StatusCreated, map[string]any{"ok": true}, nil
}

func (s *Server) deleteNetwork(r *http.Request) (int, any, error) {
	var in resourceInput
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	id := in.ID
	if id == "" {
		id = in.Name
	}
	if err := modules.DeleteStackNetwork(s.stackContext(), in.HostID, id); err != nil {
		return 0, nil, err
	}
	_ = s.opts.Store.Audit("container.network.delete", id, in.HostID, "system")
	return http.StatusOK, map[string]any{"ok": true}, nil
}

func (s *Server) createVolume(r *http.Request) (int, any, error) {
	var in resourceInput
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	if err := modules.CreateStackVolume(s.stackContext(), in.HostID, in.Name); err != nil {
		return 0, nil, err
	}
	_ = s.opts.Store.Audit("container.volume.create", in.Name, in.HostID, "system")
	return http.StatusCreated, map[string]any{"ok": true}, nil
}

func (s *Server) deleteVolume(r *http.Request) (int, any, error) {
	var in resourceInput
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	name := in.Name
	if name == "" {
		name = in.ID
	}
	if err := modules.DeleteStackVolume(s.stackContext(), in.HostID, name); err != nil {
		return 0, nil, err
	}
	_ = s.opts.Store.Audit("container.volume.delete", name, in.HostID, "system")
	return http.StatusOK, map[string]any{"ok": true}, nil
}
