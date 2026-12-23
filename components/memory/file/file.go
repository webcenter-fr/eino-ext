package file

import (
	"bufio"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/schema"
	"github.com/goccy/go-json"
	"github.com/webcenter-fr/eino-ext/components/memory"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/fileutil"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/validate"
)

// FileMemoryConfig defines the configuration for FileMemory.
//
//nolint:revive // FileMemoryConfig is the established public name; renaming would break API consumers.
type FileMemoryConfig struct {
	Dir           string `validate:"omitempty" jsonschema:"description=Directory path for storing memory files,default=/tmp/eino/memory"`
	MaxWindowSize int    `validate:"gte=0" jsonschema:"description=Maximum number of messages to keep in the window"`

	// TokenCounter is the function used to count tokens. Defaults to memory.DefaultTokenCounter.
	TokenCounter memory.TokenCounter

	// MaxWindowTokens is the maximum token budget for GetWindow. 0 means no token cap.
	MaxWindowTokens int `validate:"gte=0" jsonschema:"description=Maximum token budget for GetWindow, 0 means no cap"`
}

// FileMemory can store messages of each conversation
//
//nolint:revive // FileMemory is the established public name.
type FileMemory struct {
	mu sync.Mutex

	// root is the configured memory directory, opened with os.OpenRoot. Every
	// filesystem operation goes through it, which confines all access beneath
	// the directory and refuses symlink escapes.
	root            *os.Root
	maxWindowSize   int
	tokenCounter    memory.TokenCounter
	maxWindowTokens int
	conversations   map[string]map[string]*FileConversation
}

// FileConversation represents a conversation stored in a file.
//
//nolint:revive // FileConversation is the established public name.
type FileConversation struct {
	mu sync.Mutex

	UserId     string            `json:"userId"`
	ID         string            `json:"id"`
	Messages   []*schema.Message `json:"messages"`
	Activities []json.RawMessage `json:"-"`

	// root is the os.Root that confines all filesystem access, and filePath is
	// the path of the conversation file *relative to that root*
	// ("<userId>/<id>.jsonl"). Both segments are validated by
	// memory.ValidateIDSegment before the conversation is created, so the
	// relative path cannot escape the root.
	root     *os.Root
	filePath string

	maxWindowSize   int
	tokenCounter    memory.TokenCounter
	maxWindowTokens int
}

// GetDefaultMemory returns a new FileMemory configured with default settings.
func GetDefaultMemory() (memory.Memory, error) {
	return NewFileMemory(FileMemoryConfig{
		MaxWindowSize: 10,
	})
}

// NewFileMemory creates a new file-based memory backend.
func NewFileMemory(cfg FileMemoryConfig) (memory.Memory, error) {
	if cfg.Dir == "" {
		cfg.Dir = "/tmp/eino/memory"
	}
	if err := validate.Struct(&cfg); err != nil {
		return nil, err
	}
	if err := fileutil.ValidateRootDir(cfg.Dir); err != nil {
		return nil, errors.Wrap(err, "invalid memory directory")
	}
	if err := os.MkdirAll(cfg.Dir, 0o750); err != nil {
		return nil, errors.Wrap(err, "failed to create memory directory")
	}
	root, err := os.OpenRoot(cfg.Dir)
	if err != nil {
		return nil, errors.Wrap(err, "failed to open memory directory")
	}

	tc := cfg.TokenCounter
	if tc == nil {
		tc = memory.DefaultTokenCounter
	}

	return &FileMemory{
		root:            root,
		maxWindowSize:   cfg.MaxWindowSize,
		tokenCounter:    tc,
		maxWindowTokens: cfg.MaxWindowTokens,
		conversations:   make(map[string]map[string]*FileConversation),
	}, nil
}

// GetConversation returns a conversation by user and id, creating it if
// createIfNotExist is true.
//
// Both ids are validated with memory.ValidateIDSegment before any filesystem
// access, and all file operations are confined to the configured root
// directory.
func (m *FileMemory) GetConversation(userId string, id string, createIfNotExist bool) (memory.Conversation, error) {
	if err := memory.ValidateConversationIDs(userId, id); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	filePath := path.Join(userId, id+".jsonl")

	if _, ok := m.conversations[userId]; !ok {
		if _, err := m.root.Stat(userId); errors.Is(err, fs.ErrNotExist) {
			if err := m.root.MkdirAll(userId, 0o750); err != nil {
				return nil, errors.Wrap(err, "failed to create directory for conversation")
			}
		}
		m.conversations[userId] = make(map[string]*FileConversation)
	}

	if _, ok := m.conversations[userId][id]; !ok {
		con := m.newConversation(userId, id, filePath)
		if _, err := m.root.Stat(filePath); errors.Is(err, fs.ErrNotExist) {
			if !createIfNotExist {
				// Nothing on disk to load: return the empty conversation.
				m.conversations[userId][id] = con
				return con, nil
			}
			if err := m.root.WriteFile(filePath, []byte(""), 0o600); err != nil {
				return nil, errors.Wrap(err, "failed to create file for conversation")
			}
		}
		_ = con.Load()
		m.conversations[userId][id] = con
	}

	return m.conversations[userId][id], nil
}

// newConversation builds a FileConversation bound to m's root. The caller must
// hold m.mu.
func (m *FileMemory) newConversation(userId, id, filePath string) *FileConversation {
	return &FileConversation{
		UserId:          userId,
		ID:              id,
		Messages:        make([]*schema.Message, 0),
		root:            m.root,
		filePath:        filePath,
		maxWindowSize:   m.maxWindowSize,
		tokenCounter:    m.tokenCounter,
		maxWindowTokens: m.maxWindowTokens,
	}
}

// ListConversations returns all conversation IDs for the given user.
func (m *FileMemory) ListConversations(userId string) ([]string, error) {
	if err := memory.ValidateIDSegment("userId", userId); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	entries, err := fs.ReadDir(m.root.FS(), userId)
	if err != nil {
		return nil, errors.Wrap(err, "failed to read directory")
	}

	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		ids = append(ids, strings.TrimSuffix(entry.Name(), ".jsonl"))
	}

	return ids, nil
}

// DeleteConversation removes a conversation from memory and disk.
func (m *FileMemory) DeleteConversation(userId string, id string) error {
	if err := memory.ValidateConversationIDs(userId, id); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	filePath := path.Join(userId, id+".jsonl")
	if err := m.root.Remove(filePath); err != nil {
		return errors.Wrap(err, "failed to delete file")
	}
	_ = m.root.Remove(filePath + ".activities")

	delete(m.conversations[userId], id)
	return nil
}

// Append adds a message to the end of the conversation.
func (c *FileConversation) Append(msg *schema.Message) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.Messages = append(c.Messages, msg)

	_ = c.Save(msg)
}

// GetFullMessages returns all messages in the conversation.
func (c *FileConversation) GetFullMessages() []*schema.Message {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.Messages
}

// GetMessages returns messages bounded by MaxWindowSize (backward-compatible).
func (c *FileConversation) GetMessages() []*schema.Message {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.maxWindowSize > 0 && len(c.Messages) > c.maxWindowSize {
		return c.Messages[len(c.Messages)-c.maxWindowSize:]
	}

	return c.Messages
}

// AppendSummary adds a summary-marked message to the conversation (non-destructive).
// It ensures the summary marker is set before appending.
func (c *FileConversation) AppendSummary(summary *schema.Message) {
	// Ensure the marker is present
	if summary.Extra == nil {
		summary.Extra = make(map[string]any)
	}
	summary.Extra[memory.SummaryMarkerKey] = true

	c.Append(summary)
}

// LastSummaryIndex returns the index of the last summary message in Messages, or -1.
func (c *FileConversation) LastSummaryIndex() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.lastSummaryIndexLocked()
}

// lastSummaryIndexLocked is the non-locking version for internal use.
func (c *FileConversation) lastSummaryIndexLocked() int {
	return memory.LastSummaryIndex(c.Messages)
}

// GetWindow returns [last summary + following messages], bounded by a token budget.
// If budget <= 0, MaxWindowTokens is used; if that is also 0, no token cap is applied.
//
// Trimming uses binary search (O(log N) calls to tokenCounter) assuming the counter is
// monotonically non-decreasing with more messages, which holds for any additive counter.
// The summary (if present) and the last message are always preserved.
func (c *FileConversation) GetWindow(budget int) []*schema.Message {
	c.mu.Lock()
	defer c.mu.Unlock()

	return memory.SelectWindow(c.Messages, c.tokenCounter, budget, c.maxWindowTokens)
}

// CountTokens counts the tokens of the current window using the injected TokenCounter.
func (c *FileConversation) CountTokens() int {
	window := c.GetWindow(0)
	return c.tokenCounter(window)
}

// GetActivities returns all stored activity events.
func (c *FileConversation) GetActivities() []json.RawMessage {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Activities
}

// SetActivities replaces all stored activity events.
func (c *FileConversation) SetActivities(raw []json.RawMessage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Activities = raw
	c.saveActivities()
}

func (c *FileConversation) activitiesPath() string {
	return c.filePath + ".activities"
}

func (c *FileConversation) saveActivities() {
	data, err := json.Marshal(c.Activities)
	if err != nil {
		return
	}
	_ = c.root.WriteFile(c.activitiesPath(), data, 0o600)
}

// Load reads the conversation from its backing file.
func (c *FileConversation) Load() error {
	reader, err := c.root.Open(c.filePath)
	if err != nil {
		return errors.Wrap(err, "failed to open file")
	}
	defer func() { _ = reader.Close() }()

	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		line := scanner.Text()
		var msg schema.Message
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			return errors.Wrap(err, "failed to unmarshal message")
		}
		c.Messages = append(c.Messages, &msg)
	}

	if err := scanner.Err(); err != nil {
		return errors.Wrap(err, "scanner error")
	}

	data, err := c.root.ReadFile(c.activitiesPath())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return errors.Wrap(err, "failed to read activities file")
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &c.Activities); err != nil {
			return errors.Wrap(err, "failed to unmarshal activities")
		}
	}

	return nil
}

// Save persists the conversation to its backing file.
func (c *FileConversation) Save(msg *schema.Message) error {
	str, _ := json.Marshal(msg)

	// Append to file
	f, err := c.root.OpenFile(c.filePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return errors.Wrap(err, "failed to open message file")
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Write(str); err != nil {
		return errors.Wrap(err, "failed to write message")
	}
	if _, err := f.WriteString("\n"); err != nil {
		return errors.Wrap(err, "failed to write message newline")
	}
	return nil
}

// GetUpdatedAt returns the RFC3339 modification time of the backing .jsonl
// file. Returns "" when the file cannot be stat'd.
func (c *FileConversation) GetUpdatedAt() string {
	c.mu.Lock()
	defer c.mu.Unlock()

	info, err := c.root.Stat(c.filePath)
	if err != nil {
		return ""
	}
	return info.ModTime().UTC().Format(time.RFC3339)
}
