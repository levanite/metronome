package modules

import (
	"encoding/json"
	"testing"

	"metronome/internal/store"
)

// seedHost adds a host with a fixed ID so module config keyed by host ID can be
// saved through the validating paths.
func seedHost(t *testing.T, st *store.Store, id string) {
	t.Helper()
	var doc struct {
		SchemaVersion int                        `json:"schemaVersion"`
		Revision      int                        `json:"revision"`
		Hosts         []map[string]any           `json:"hosts"`
		Keys          []map[string]any           `json:"keys"`
		Config        map[string]json.RawMessage `json:"config"`
	}
	if err := json.Unmarshal(st.Document(), &doc); err != nil {
		t.Fatal(err)
	}
	for _, h := range doc.Hosts {
		if h["id"] == id {
			return
		}
	}
	doc.Hosts = append(doc.Hosts, map[string]any{
		"id": id, "name": id, "address": "10.0.0.1", "port": 22,
		"username": "root", "authMethod": "password",
	})
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyDocument(raw); err != nil {
		t.Fatal(err)
	}
}
