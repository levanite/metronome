package store

import (
	"encoding/json"
	"io"
	"os"
	"sort"
	"strings"
)

// Audit files rotate at 10 MiB. ListAudit reads the tail of both files, which
// is enough for the UI's capped page without parsing the whole history.
var auditRotateBytes int64 = 10 << 20

const auditTailBytes int64 = 1 << 20

type AuditEntry struct {
	ID     int    `json:"id"`
	TS     string `json:"ts"`
	Actor  string `json:"actor"`
	Action string `json:"action"`
	Target string `json:"target,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// --- audit ----------------------------------------------------------------

func (s *Store) Audit(action, target, detail, actor string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.auditSeq++
	entry := AuditEntry{
		ID:     s.auditSeq,
		TS:     timestamp(),
		Actor:  actor,
		Action: action,
		Target: target,
		Detail: detail,
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}

	if info, err := os.Stat(s.auditPath); err == nil && info.Size() >= auditRotateBytes {
		_ = os.Rename(s.auditPath, s.auditPath+".1")
	}
	f, err := os.OpenFile(s.auditPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

func auditSeqFromFile(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if lines[i] == "" {
			continue
		}
		var e AuditEntry
		if json.Unmarshal([]byte(lines[i]), &e) == nil && e.ID > 0 {
			return e.ID
		}
	}
	return 0
}

func readTail(path string, limit int64) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil
	}
	start := info.Size() - limit
	if start < 0 {
		start = 0
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return nil
	}
	return data
}

func (s *Store) ListAudit(limit int) []AuditEntry {
	s.mu.Lock()
	defer s.mu.Unlock()

	entries := []AuditEntry{}
	for _, path := range []string{s.auditPath + ".1", s.auditPath} {
		for _, line := range strings.Split(string(readTail(path, auditTailBytes)), "\n") {
			if line == "" {
				continue
			}
			var e AuditEntry
			if json.Unmarshal([]byte(line), &e) == nil && e.ID > 0 {
				entries = append(entries, e)
			}
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
	if limit > 0 && len(entries) > limit {
		entries = entries[len(entries)-limit:]
	}
	// Newest first.
	for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
		entries[i], entries[j] = entries[j], entries[i]
	}
	return entries
}
