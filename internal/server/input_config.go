package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	"metronome/internal/apperr"
	"metronome/internal/configdoc"
)

func readConfigBody(r *http.Request) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
	if err != nil {
		return nil, apperr.New(400, "cannot read config body")
	}
	if len(body) == 0 {
		return nil, apperr.New(400, "config body is required")
	}
	if len(body) > 1<<20 {
		return nil, apperr.New(413, "config body is too large (max 1 MiB)")
	}
	return body, nil
}

type configFilesInput struct {
	Revision int              `json:"revision"`
	Files    []configdoc.File `json:"files"`
}

func parseConfigFiles(r *http.Request) (int, []configdoc.File, error) {
	body, err := readConfigBody(r)
	if err != nil {
		return 0, nil, err
	}
	var in configFilesInput
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return 0, nil, apperr.New(400, "invalid JSON body: %v", err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return 0, nil, apperr.New(400, "invalid JSON body: trailing data")
	}
	if in.Files == nil {
		return 0, nil, apperr.New(400, `"files" is required`)
	}
	return in.Revision, in.Files, nil
}
