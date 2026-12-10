package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAuditRotatesAndKeepsSequence(t *testing.T) {
	old := auditRotateBytes
	auditRotateBytes = 256
	defer func() { auditRotateBytes = old }()

	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		if err := st.Audit("test.event", "target", "detail", "system"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "audit.log.1")); err != nil {
		t.Fatalf("audit log did not rotate: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err := reopened.Audit("test.after", "target", "", "system"); err != nil {
		t.Fatal(err)
	}
	entries := reopened.ListAudit(20)
	if len(entries) < 2 {
		t.Fatalf("expected entries from both files, got %d", len(entries))
	}
	if entries[0].Action != "test.after" {
		t.Fatalf("newest entry = %q", entries[0].Action)
	}
	if entries[0].ID <= entries[1].ID {
		t.Fatalf("audit ids are not increasing: %d then %d", entries[0].ID, entries[1].ID)
	}
}
