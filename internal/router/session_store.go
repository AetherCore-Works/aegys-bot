package router

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
)

// SessionStore persists platform:chatID -> conversationID mappings in an atomic JSON file.
type SessionStore struct {
	path string
}

// NewSessionStore creates a JSON-backed SessionStore at path.
func NewSessionStore(path string) *SessionStore {
	return &SessionStore{path: path}
}

// Load reads persisted sessions from disk, returning an empty map if the file does not exist yet.
func (s *SessionStore) Load() (map[string]string, error) {
	if s == nil || s.path == "" {
		return map[string]string{}, nil
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]string{}, nil
		}
		return nil, err
	}
	if len(raw) == 0 {
		return map[string]string{}, nil
	}
	out := make(map[string]string)
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// Save atomically writes a snapshot of sessions to disk via a temp file + rename.
func (s *SessionStore) Save(sessions map[string]string) error {
	if s == nil || s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	copyMap := make(map[string]string, len(sessions))
	maps.Copy(copyMap, sessions)
	raw, err := json.MarshalIndent(copyMap, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
