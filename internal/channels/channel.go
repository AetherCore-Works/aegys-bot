package channels

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

// Sender is implemented by every outbound channel adapter (Discord, Telegram, WhatsApp, Mock).
type Sender interface {
	Platform() string
	Send(ctx context.Context, recipient, text string) error
}

// FileAttachment represents a binary file/media payload delivered to a channel.
type FileAttachment struct {
	Filename string
	MimeType string
	Caption  string
	Data     []byte
}

// FileSender is an optional extension implemented by channels capable of delivering media/files.
type FileSender interface {
	SendFile(ctx context.Context, recipient string, file FileAttachment) error
}

// ActionButton describes an interactive 1-click button delivered alongside an outbound message.
type ActionButton struct {
	Label   string `json:"label"`
	Command string `json:"command"`
	Row     int    `json:"row,omitempty"`
}

// ButtonSender is an optional extension implemented by channels capable of delivering interactive buttons.
type ButtonSender interface {
	SendWithButtons(ctx context.Context, recipient, text string, buttons []ActionButton) error
}

// Registry maps platform names to their active outbound Sender adapters.
type Registry struct {
	mu      sync.RWMutex
	senders map[string]Sender
}

func NewRegistry() *Registry {
	return &Registry{senders: make(map[string]Sender)}
}

func (r *Registry) Register(s Sender) {
	if s == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.senders[strings.ToLower(strings.TrimSpace(s.Platform()))] = s
}

func (r *Registry) Send(ctx context.Context, platform, recipient, text string) error {
	key := strings.ToLower(strings.TrimSpace(platform))
	r.mu.RLock()
	s, ok := r.senders[key]
	r.mu.RUnlock()
	if !ok {
		return fmt.Errorf("channel %q is not enabled", platform)
	}
	return s.Send(ctx, recipient, text)
}

func (r *Registry) SendFile(ctx context.Context, platform, recipient string, file FileAttachment) error {
	key := strings.ToLower(strings.TrimSpace(platform))
	r.mu.RLock()
	s, ok := r.senders[key]
	r.mu.RUnlock()
	if !ok {
		return fmt.Errorf("channel %q is not enabled", platform)
	}
	fs, ok := s.(FileSender)
	if !ok {
		return fmt.Errorf("channel %q does not support file attachments", platform)
	}
	return fs.SendFile(ctx, recipient, file)
}

// SendWithButtons delivers an outbound message with interactive buttons when supported by the target channel,
// falling back gracefully to plain Send on text-only channels (e.g. WhatsApp).
func (r *Registry) SendWithButtons(ctx context.Context, platform, recipient, text string, buttons []ActionButton) error {
	key := strings.ToLower(strings.TrimSpace(platform))
	r.mu.RLock()
	s, ok := r.senders[key]
	r.mu.RUnlock()
	if !ok {
		return fmt.Errorf("channel %q is not enabled", platform)
	}
	if len(buttons) > 0 {
		if bs, ok := s.(ButtonSender); ok {
			return bs.SendWithButtons(ctx, recipient, text, buttons)
		}
	}
	return s.Send(ctx, recipient, text)
}

func (r *Registry) EnabledPlatforms() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.senders))
	for k := range r.senders {
		out = append(out, k)
	}
	return out
}
