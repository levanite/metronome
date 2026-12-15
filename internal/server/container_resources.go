package server

import (
	"net/http"
	"strings"

	"metronome/internal/modules"
)

type resourceInput struct {
	HostID string `json:"hostId"`
	Name   string `json:"name"`
	ID     string `json:"id"`
	Driver string `json:"driver"`
	Image  string `json:"image"`
	Action string `json:"action"`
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

func (s *Server) deleteImage(r *http.Request) (int, any, error) {
	var in resourceInput
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	ref := in.Image
	if ref == "" {
		ref = in.Name
	}
	if ref == "" {
		ref = in.ID
	}
	if err := modules.DeleteStackImage(s.stackContext(), in.HostID, ref); err != nil {
		return 0, nil, err
	}
	_ = s.opts.Store.Audit("container.image.delete", ref, in.HostID, "system")
	return http.StatusOK, map[string]any{"ok": true}, nil
}

func (s *Server) pruneImages(r *http.Request) (int, any, error) {
	var in resourceInput
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	result, err := modules.PruneStackImages(s.stackContext(), in.HostID)
	if err != nil {
		return 0, nil, err
	}
	_ = s.opts.Store.Audit("container.image.prune", in.HostID, in.HostID, "system")
	return http.StatusOK, result, nil
}

func (s *Server) containerAction(r *http.Request) (int, any, error) {
	var in resourceInput
	if err := decodeJSON(r, &in); err != nil {
		return 0, nil, err
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	if err := modules.ApplyStackContainer(s.stackContext(), in.HostID, in.ID, action); err != nil {
		return 0, nil, err
	}
	label := in.Name
	if label == "" {
		label = in.ID
	}
	_ = s.opts.Store.Audit("container."+action, label, in.HostID, "system")
	return http.StatusOK, map[string]any{"ok": true}, nil
}
