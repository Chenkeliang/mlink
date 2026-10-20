package codex

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
)

// MemoryEnv is the existing process-wide opt-out used by unattended Agents.
const MemoryEnv = "MLINK_MEMORY"

func MemoryDisabled(getenv func(string) string) bool {
	return strings.EqualFold(strings.TrimSpace(getenv(MemoryEnv)), "off")
}

func isGeneratedPrompt(prompt string) bool {
	text := strings.TrimSpace(prompt)
	return strings.HasPrefix(text, "This is an app-generated request for a suggested next user message. The user did not write this message.") ||
		(strings.HasPrefix(text, "<heartbeat>") && strings.Contains(text, "<automation_id>"))
}

// TurnSkips carries an exclusion from the prompt hook to the separate Stop hook.
type TurnSkips interface {
	Mark(string) error
	Take(string) bool
}

// FileTurnSkips stores no message text, only one hashed marker per excluded turn.
type FileTurnSkips struct {
	Dir string
}

func (s FileTurnSkips) path(key string) string {
	hash := sha256.Sum256([]byte(key))
	return filepath.Join(s.Dir, hex.EncodeToString(hash[:16]))
}

func (s FileTurnSkips) Mark(key string) error {
	if err := os.MkdirAll(s.Dir, 0700); err != nil {
		return err
	}
	return os.WriteFile(s.path(key), nil, 0600)
}

func (s FileTurnSkips) Take(key string) bool {
	return os.Remove(s.path(key)) == nil
}
