package server

import (
	"net/http"
)

// exportArchive builds an encrypted ZIP of the full instance. It contains the
// declarative config files in their folders (state.json, hosts.json, keys.json,
// modules/*.json) plus payload.enc, which holds private keys, SSH/sudo
// passwords, and instance settings encrypted with the request password.
func (s *Server) exportArchive(r *http.Request) (*rawResponse, error) {
	password, err := parseExportPassword(r)
	if err != nil {
		return nil, err
	}
	name, data, err := s.backup().Export(password)
	if err != nil {
		return nil, err
	}
	return &rawResponse{
		Status:      http.StatusOK,
		ContentType: "application/zip",
		Filename:    name,
		Body:        data,
	}, nil
}

// importArchive restores an export into this instance. It re-encrypts imported
// secrets with the local vault, creates new records (never overwrites existing
// hosts by name), and optionally replaces the module config.
func (s *Server) importArchive(r *http.Request) (status int, body any, err error) {
	defer func() {
		if err != nil {
			_ = s.opts.Store.Audit("archive.import_failed", "", err.Error(), "system")
		}
	}()
	req, err := parseImportUpload(r)
	if err != nil {
		return 0, nil, err
	}
	result, err := s.backup().Import(req)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, result, nil
}
