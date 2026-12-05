// Port of DSH packages/core/agent-loop/src/runtime-context.ts.
//
// Durable admission state for the dynamic runtime-context snapshot.

package agentloop

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// SourceRuntimeContext is the `runtime-context` MessageSource kind (DSH
// MessageSourceMap `runtime-context`: `{kind} & ContextFormed`).
const SourceRuntimeContext = "runtime-context"

const runtimeContextCleared = "<system-reminder>\nCurrent runtime context: none. Earlier runtime-context snapshots no longer apply.\n</system-reminder>"

var closingReminder = regexp.MustCompile(`(?i)</system-reminder\s*>`)

// runtimeContextSource is the JSON form of a runtime-context source.
type runtimeContextSource struct {
	Kind     string                       `json:"kind"`
	Form     string                       `json:"form"`
	Sections []llm.ContextSnapshotSection `json:"sections"`
}

func isOwned(message llm.Message) bool { return message.Source.Kind == SourceRuntimeContext }

// sectionsOf reads the structured snapshot contributions; older
// runtime-context messages may omit them (nil, false).
func sectionsOf(message llm.Message) ([]llm.ContextSnapshotSection, bool) {
	if message.Source.Kind != SourceRuntimeContext || message.Source.Raw == nil {
		return nil, false
	}
	var fields struct {
		Form     string                        `json:"form"`
		Sections *[]llm.ContextSnapshotSection `json:"sections"`
	}
	if json.Unmarshal(message.Source.Raw, &fields) != nil || fields.Form != llm.ContextFormSnapshot || fields.Sections == nil {
		return nil, false
	}
	return *fields.Sections, true
}

// userMessageOf decodes a `user/message` event's message.
func userMessageOf(event session.SessionEvent) (llm.Message, bool) {
	if event.Type != session.EventUserMessage {
		return llm.Message{}, false
	}
	message, err := session.DecodeData[llm.Message](event)
	return message, err == nil
}

// retainedSnapshot is the last retained runtime-context snapshot.
type retainedSnapshot struct {
	seq         session.SessionSeq
	sections    []llm.ContextSnapshotSection
	hasSections bool
}

// RuntimeContextProjection tracks the last retained runtime-context snapshot
// without owning its commit.
type RuntimeContextProjection struct {
	session *session.Session
	mu      sync.Mutex
	// everExisted is false while no snapshot ever existed (DSH `undefined`);
	// retained nil with everExisted means none is retained (DSH `null`).
	everExisted bool
	retained    *retainedSnapshot
}

// NewRuntimeContextProjection restores projection state once, then follows
// authoritative session events through ctx (the agent-scoped event context).
func NewRuntimeContextProjection(ctx cordis.Context, s *session.Session) (*RuntimeContextProjection, error) {
	p := &RuntimeContextProjection{session: s}
	surface := s.Surface().Nodes()
	events := s.SnapshotEvents(0, -1)
	for i := len(events) - 1; i >= 0; i-- {
		event := events[i]
		message, ok := userMessageOf(event)
		if !ok || !isOwned(message) {
			continue
		}
		p.everExisted = true
		if slices.Contains(surface, event.Seq) {
			sections, has := sectionsOf(message)
			p.retained = &retainedSnapshot{seq: event.Seq, sections: sections, hasSections: has}
			break
		}
	}
	_, err := session.OnEvent(ctx, func(subject *session.Session, event session.SessionEvent) {
		if subject != s {
			return
		}
		if message, ok := userMessageOf(event); ok && isOwned(message) {
			sections, has := sectionsOf(message)
			p.mu.Lock()
			p.everExisted = true
			p.retained = &retainedSnapshot{seq: event.Seq, sections: sections, hasSections: has}
			p.mu.Unlock()
			return
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.retained != nil && session.IsReplacementSurfaceEvent(event) && slices.Contains(event.SourceEventSeqs, p.retained.seq) {
			p.retained = nil
		}
	})
	if err != nil {
		return nil, err
	}
	return p, nil
}

func sameSections(a, b []llm.ContextSnapshotSection) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	left, errA := json.Marshal(a)
	right, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(left, right)
}

// Project creates an uncommitted reminder only when the retained value
// differs. The first snapshot omits supersession; later snapshots also
// override facts retained in compaction summaries. Proposals do not advance
// committed state. It returns nil when no update is needed.
func (p *RuntimeContextProjection) Project(sections []llm.ContextSnapshotSection) *llm.Message {
	p.mu.Lock()
	everExisted, retained := p.everExisted, p.retained
	p.mu.Unlock()
	if !everExisted && len(sections) == 0 {
		return nil
	}
	if retained != nil && retained.hasSections && sameSections(retained.sections, sections) {
		return nil
	}
	intro := "The following information describes your current session:"
	if everExisted {
		intro = "The following information describes your current session. It replaces earlier versions of this context, including any retained in conversation summaries."
	}
	texts := make([]string, len(sections))
	for i, section := range sections {
		texts[i] = section.Text
	}
	body := closingReminder.ReplaceAllStringFunc(strings.Join(texts, "\n\n"), func(tag string) string {
		return `<\` + tag[1:]
	})
	snapshot := runtimeContextCleared
	if len(sections) > 0 {
		snapshot = "<system-reminder>\n" + intro + "\n\n" + body + "\n</system-reminder>"
	}
	if sections == nil {
		sections = []llm.ContextSnapshotSection{}
	}
	raw, _ := json.Marshal(runtimeContextSource{Kind: SourceRuntimeContext, Form: llm.ContextFormSnapshot, Sections: sections})
	message := llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock(snapshot)},
		llm.MessageSource{Kind: SourceRuntimeContext, Raw: raw},
	)
	return &message
}
