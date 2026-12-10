package modules

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

// decodeConfig decodes a module's config strictly: unknown fields and trailing
// JSON are rejected so a typo in the definitive config fails instead of being
// silently ignored.
func decodeConfig(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("unexpected trailing data")
	}
	return nil
}
