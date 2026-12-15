package server

import (
	"io"
	"net/http"

	"metronome/internal/apperr"
	"metronome/internal/backup"
)

func parseExportPassword(r *http.Request) (string, error) {
	var in struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &in); err != nil {
		return "", err
	}
	if len(in.Password) < 8 {
		return "", apperr.New(400, "password must be at least 8 characters")
	}
	return in.Password, nil
}

func parseImportUpload(r *http.Request) (backup.ImportRequest, error) {
	// Cap the whole request so a huge upload cannot exhaust the controller.
	r.Body = io.NopCloser(io.LimitReader(r.Body, 40<<20))
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		return backup.ImportRequest{}, apperr.New(400, "invalid upload")
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		return backup.ImportRequest{}, apperr.New(400, "archive file is required")
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, (25<<20)+1))
	if err != nil {
		return backup.ImportRequest{}, apperr.New(400, "cannot read archive")
	}
	if len(data) > 25<<20 {
		return backup.ImportRequest{}, apperr.New(400, "archive too large")
	}

	password := r.PostFormValue("password")
	if password == "" {
		return backup.ImportRequest{}, apperr.New(400, "password is required")
	}
	overwrite := r.PostFormValue("overwriteConfig")
	return backup.ImportRequest{
		Data:            data,
		Password:        password,
		OverwriteConfig: overwrite == "true" || overwrite == "on" || overwrite == "1",
	}, nil
}
