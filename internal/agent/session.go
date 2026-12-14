package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/njcx/prajnaeye/internal/llm"
)

// Store persists a transcript to disk so sessions can be resumed.
type Store struct {
	Path string
}

// sessionFile is the on-disk transcript format.
type sessionFile struct {
	UpdatedAt string        `json:"updated_at"`
	Usage     llm.Usage     `json:"usage"`
	Messages  []llm.Message `json:"messages"`
}

// NewStore creates a store bound to a file path.
func NewStore(path string) *Store { return &Store{Path: path} }

// Save writes the transcript atomically.
func (s *Store) Save(msgs []llm.Message, usage llm.Usage) error {
	if s == nil || s.Path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o755); err != nil {
		return err
	}
	payload := sessionFile{
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		Usage:     usage,
		Messages:  msgs,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.Path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.Path)
}

// Load reads a transcript, returning an empty slice when it is missing.
func (s *Store) Load() ([]llm.Message, llm.Usage, error) {
	if s == nil || s.Path == "" {
		return nil, llm.Usage{}, nil
	}
	data, err := os.ReadFile(s.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, llm.Usage{}, nil
		}
		return nil, llm.Usage{}, err
	}
	var payload sessionFile
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, llm.Usage{}, err
	}
	return payload.Messages, payload.Usage, nil
}
