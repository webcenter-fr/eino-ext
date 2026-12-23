package memory

import (
	"path/filepath"
	"strings"
	"unicode"

	"emperror.dev/errors"

	"github.com/webcenter-fr/eino-ext/libs/counter"
)

// MaxIDLength is the maximum accepted length, in bytes, of a user id or
// conversation id passed to a Memory implementation.
const MaxIDLength = 128

// TokenCounter estimates token counts for conversation messages.
type TokenCounter = counter.TokenCounter

// DefaultTokenCounter is the default heuristic token counter.
var DefaultTokenCounter = counter.DefaultTokenCounter

// Memory is the interface for cross-request conversation storage.
type Memory interface {
	// GetConversation returns the conversation with the given id. If createIfNotExist is true and the conversation does not exist, it creates a new conversation.
	GetConversation(userId string, id string, createIfNotExist bool) (Conversation, error)

	// ListConversations returns a list of conversation ids for the given user.
	ListConversations(userId string) ([]string, error)

	// DeleteConversation deletes the conversation with the given id.
	DeleteConversation(userId string, id string) error
}

// ValidateConversationIDs validates the (userId, id) pair every Memory
// implementation receives. Call it before any filesystem or network access.
func ValidateConversationIDs(userId, id string) error {
	if err := ValidateIDSegment("userId", userId); err != nil {
		return err
	}
	return ValidateIDSegment("id", id)
}

// ValidateIDSegment rejects user and conversation id values that could escape
// the per-tenant directory layout used by Memory implementations.
//
// Rejected values are:
//   - empty strings
//   - "." and ".."
//   - any value containing ".." (defeats "<userId>/<id>.jsonl" joins)
//   - any value containing a path separator ('/' or '\\')
//   - absolute paths
//   - NUL and other control characters
//   - values longer than MaxIDLength bytes
//
// The kind argument ("userId", "id", ...) only labels the returned error.
//
// Memory implementations MUST call ValidateIDSegment before any filesystem or
// network access, so that untrusted ids coming from an HTTP API or an LLM
// tool call can never address another tenant's data.
func ValidateIDSegment(kind, value string) error {
	if kind == "" {
		kind = "id"
	}
	if value == "" {
		return errors.Errorf("memory: %s must not be empty", kind)
	}
	if len(value) > MaxIDLength {
		return errors.Errorf("memory: %s must be at most %d characters, got %d", kind, MaxIDLength, len(value))
	}
	if value == "." || value == ".." {
		return errors.Errorf("memory: %s must not be %q", kind, value)
	}
	if strings.Contains(value, "..") {
		return errors.Errorf("memory: %s must not contain %q, got %q", kind, "..", value)
	}
	if strings.ContainsAny(value, `/\`) {
		return errors.Errorf("memory: %s must not contain a path separator, got %q", kind, value)
	}
	if filepath.IsAbs(value) {
		return errors.Errorf("memory: %s must not be an absolute path, got %q", kind, value)
	}
	for _, r := range value {
		if r == 0 || unicode.IsControl(r) {
			return errors.Errorf("memory: %s must not contain control characters, got %q", kind, value)
		}
	}
	return nil
}
