// Port of DSH packages/core/system-prompt/src/projection.ts.
//
// Committed system sections and pending compaction recovery folded from the
// Session log.

package systemprompt

import (
	"errors"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// CommittedSection is the effective instructions contributed by one source.
type CommittedSection struct {
	Name  string `json:"name"`
	Order int    `json:"order"`
	Text  string `json:"text"`
}

// SectionAdmissions is the committed system instructions recovered from the
// Session log. Values are immutable once returned by the fold.
type SectionAdmissions struct {
	Sections []CommittedSection `json:"sections"`
	Complete bool               `json:"complete"`
	// NeedsRebuild reports whether a compaction or a system message without
	// `source.sections` still requires a full reset.
	NeedsRebuild bool `json:"needsRebuild"`
}

func emptyState() *SectionAdmissions {
	return &SectionAdmissions{Sections: []CommittedSection{}}
}

func textAt(message llm.Message, index *int) string {
	// Session validates persisted indices; same-process writers construct text-only records.
	if index == nil || *index < 0 || *index >= len(message.Content) {
		return ""
	}
	return message.Content[*index].Text
}

func applyAdmissions(state *SectionAdmissions, event session.SessionEvent) *SectionAdmissions {
	if event.Type == "compaction/summary" {
		if state.NeedsRebuild {
			return state
		}
		next := *state
		next.NeedsRebuild = true
		return &next
	}
	if event.Type != session.EventSystemMessage {
		return state
	}
	data, err := session.DecodeData[session.SystemMessageData](event)
	if err != nil {
		return state
	}
	message := data.Message
	source := message.Source
	// Earlier releases, format migrations, and importers write whole prompts or placeholders without sections.
	if source.Sections == nil {
		return &SectionAdmissions{Sections: []CommittedSection{}, NeedsRebuild: true}
	}
	if !source.Reset && len(source.Sections) == 0 {
		return state
	}
	var names []string
	sections := map[string]CommittedSection{}
	if !source.Reset {
		for _, section := range state.Sections {
			names = append(names, section.Name)
			sections[section.Name] = section
		}
	}
	for _, section := range source.Sections {
		if section.State == "retired" {
			if _, ok := sections[section.Name]; ok {
				delete(sections, section.Name)
				names = removeName(names, section.Name)
			}
			continue
		}
		order := 0
		if section.Order != nil {
			order = *section.Order
		}
		if _, ok := sections[section.Name]; !ok {
			names = append(names, section.Name)
		}
		sections[section.Name] = CommittedSection{Name: section.Name, Order: order, Text: textAt(message, section.ContentIndex)}
	}
	out := make([]CommittedSection, 0, len(names))
	for _, name := range names {
		out = append(out, sections[name])
	}
	needsRebuild := state.NeedsRebuild
	if source.Reset {
		// Only the reset that ends a rebuild is written while one is pending.
		needsRebuild = false
	}
	return &SectionAdmissions{Sections: out, Complete: source.Complete, NeedsRebuild: needsRebuild}
}

func removeName(names []string, name string) []string {
	for i, n := range names {
		if n == name {
			return append(names[:i:i], names[i+1:]...)
		}
	}
	return names
}

// SectionAdmissionsDefinition is the host-only `systemSections` unit, owned
// by the system-prompt service.
var SectionAdmissionsDefinition = sp.ProjectionDefinition[*SectionAdmissions]{
	Key:          "systemSections",
	StateVersion: 4,
	StateSchema: sp.DecodeJSONState(func(state *SectionAdmissions) error {
		if state == nil || state.Sections == nil {
			return errors.New("invalid systemSections state")
		}
		return nil
	}),
	Init:  func(session.SessionHeader, session.SessionLogOffset) *SectionAdmissions { return emptyState() },
	Apply: applyAdmissions,
}
