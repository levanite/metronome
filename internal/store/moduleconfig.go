package store

import (
	"encoding/json"
	"fmt"
)

// ModuleConfig returns a copy of the persisted per-module config.
func (s *Store) ModuleConfig() map[string]json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]json.RawMessage, len(s.state.Config))
	for k, v := range s.state.Config {
		out[k] = append(json.RawMessage(nil), v...)
	}
	return out
}

// SetModuleConfig replaces the persisted per-module config. Prefer
// UpdateModuleConfig for read-modify-write so concurrent writers do not clobber
// each other.
func (s *Store) SetModuleConfig(cfg map[string]json.RawMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cloneStateLocked()
	next.Config = make(map[string]json.RawMessage, len(cfg))
	for name, raw := range cfg {
		if !json.Valid(raw) {
			return fmt.Errorf("module config %q is not valid JSON", name)
		}
		next.Config[name] = append(json.RawMessage(nil), raw...)
	}
	return s.commitStateLocked(next, nil)
}

// UpdateModuleConfig runs a read-modify-write under the store lock. The
// mutator receives a copy of the module's current raw config.
func (s *Store) UpdateModuleConfig(name string, mutate func(raw json.RawMessage) (json.RawMessage, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cloneStateLocked()
	saved, err := mutate(append(json.RawMessage(nil), next.Config[name]...))
	if err != nil {
		return err
	}
	if !json.Valid(saved) {
		return fmt.Errorf("module config %q is not valid JSON", name)
	}
	next.Config[name] = saved
	return s.commitStateLocked(next, nil)
}

// AttachmentFiles returns a copy of every module-owned declarative file.
func (s *Store) AttachmentFiles() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]string, len(s.state.Attachments))
	for path, content := range s.state.Attachments {
		out[path] = content
	}
	return out
}

// Attachment returns one module-owned declarative file.
func (s *Store) Attachment(path string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	content, ok := s.state.Attachments[path]
	return content, ok
}

// UpdateModuleConfigWithFiles runs a read-modify-write on a module's config and
// upserts or removes declarative files in the same commit.
func (s *Store) UpdateModuleConfigWithFiles(name string, mutate func(raw json.RawMessage) (json.RawMessage, error), upsert map[string]string, remove []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cloneStateLocked()
	saved, err := mutate(append(json.RawMessage(nil), next.Config[name]...))
	if err != nil {
		return err
	}
	if !json.Valid(saved) {
		return fmt.Errorf("module config %q is not valid JSON", name)
	}
	next.Config[name] = saved
	for rel, content := range upsert {
		if !validAttachmentPath(rel) {
			return fmt.Errorf("attachment %q: invalid path", rel)
		}
		if len(content) > maxAttachmentBytes {
			return fmt.Errorf("attachment %q is too large", rel)
		}
		next.Attachments[rel] = content
	}
	for _, rel := range remove {
		if !validAttachmentPath(rel) {
			return fmt.Errorf("attachment %q: invalid path", rel)
		}
		delete(next.Attachments, rel)
	}
	return s.commitStateLocked(next, nil)
}

// SetModuleConfigAndAttachments replaces module config and declarative files in
// one commit. It is used by imports so the payload is applied as a unit.
func (s *Store) SetModuleConfigAndAttachments(cfg map[string]json.RawMessage, attachments map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cloneStateLocked()
	next.Config = make(map[string]json.RawMessage, len(cfg))
	for name, raw := range cfg {
		if !json.Valid(raw) {
			return fmt.Errorf("module config %q is not valid JSON", name)
		}
		next.Config[name] = append(json.RawMessage(nil), raw...)
	}
	next.Attachments = make(map[string]string, len(attachments))
	for rel, content := range attachments {
		if !validAttachmentPath(rel) {
			return fmt.Errorf("attachment %q: invalid path", rel)
		}
		if len(content) > maxAttachmentBytes {
			return fmt.Errorf("attachment %q is too large", rel)
		}
		next.Attachments[rel] = content
	}
	return s.commitStateLocked(next, nil)
}
