// Port of DSH packages/core/system-prompt/src/admission.ts.
//
// System admissions built from captured contributions and committed state.

package systemprompt

import (
	"errors"
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// RenderedSection is captured instruction text (Kind "active") or a source's
// retirement notice (Kind "retired").
type RenderedSection struct {
	// Kind is "active" or "retired".
	Kind  string
	Name  string
	Order int
	// Text is the active instruction text.
	Text string
	// Replacement is the optional notice before changed text (active only).
	Replacement *string
	// Notice is the retirement notice (retired only).
	Notice   string
	Complete bool
}

func (s RenderedSection) committed() CommittedSection {
	return CommittedSection{Name: s.Name, Order: s.Order, Text: s.Text}
}

// SystemAdmission is the operation that brings committed state to the
// captured contributions: Kind "append" (Messages) or "rebuild" (Message).
type SystemAdmission struct {
	Kind     string
	Messages []llm.Message
	Message  llm.Message
}

type messageParts struct {
	content  []llm.ContentBlock
	sections []llm.SystemPromptSectionState
}

func parts() *messageParts {
	return &messageParts{content: []llm.ContentBlock{}, sections: []llm.SystemPromptSectionState{}}
}

// appendText: each contribution occupies one trimmed text block.
func (p *messageParts) appendText(text string) int {
	index := len(p.content)
	p.content = append(p.content, llm.TextBlock(strings.TrimSpace(text)))
	return index
}

func (p *messageParts) appendSection(section CommittedSection, notice *string) {
	var noticeIndex []int
	if notice != nil && len(*notice) > 0 {
		noticeIndex = []int{p.appendText(*notice)}
	}
	order := section.Order
	contentIndex := p.appendText(section.Text)
	p.sections = append(p.sections, llm.SystemPromptSectionState{
		Name: section.Name, Order: &order, State: "active", ContentIndex: &contentIndex, NoticeIndex: noticeIndex,
	})
}

func (p *messageParts) appendRetirement(section RenderedSection) {
	p.sections = append(p.sections, llm.SystemPromptSectionState{
		Name: section.Name, State: "retired", NoticeIndex: []int{p.appendText(section.Notice)},
	})
}

func (p *messageParts) message(reset, complete bool) llm.Message {
	return llm.CreateMessage(llm.Message{
		Role:    llm.RoleSystem,
		Content: p.content,
		Source:  llm.MessageSource{Kind: llm.SourceSystemPrompt, Sections: p.sections, Reset: reset, Complete: complete},
	})
}

func supersession(complete, hasInstructions bool) string {
	if !hasInstructions {
		return "From this point onward, none of the earlier system-prompt sections apply."
	}
	if complete {
		return "From this point onward, the following complete system prompt replaces all earlier system-prompt sections."
	}
	return "From this point onward, the following system-prompt sections replace all earlier system-prompt sections."
}

// AssertDistinctSections rejects contributions that cannot be attributed to
// one named source.
func AssertDistinctSections(sections []RenderedSection) error {
	names := map[string]bool{}
	for _, section := range sections {
		if section.Name == "" {
			return errors.New("assembled prompt section name must be nonempty")
		}
		if names[section.Name] {
			return fmt.Errorf("duplicate assembled prompt section %q", section.Name)
		}
		names[section.Name] = true
	}
	return nil
}

// AssembleSystemAdmission compares captured source values with the
// committed state: append deltas or one rebuilt head; none once the same
// contributions are committed.
func AssembleSystemAdmission(state *SectionAdmissions, sections []RenderedSection) SystemAdmission {
	previous := map[string]CommittedSection{}
	for _, section := range state.Sections {
		previous[section.Name] = section
	}
	var eligible []RenderedSection
	complete := false
	for _, section := range sections {
		if _, ok := previous[section.Name]; section.Kind != "retired" || ok {
			eligible = append(eligible, section)
		}
		if section.Complete {
			complete = true
		}
	}
	if state.NeedsRebuild {
		return SystemAdmission{Kind: "rebuild", Message: rebuildSystemPrompt(previous, eligible, complete)}
	}
	if complete != state.Complete {
		return SystemAdmission{Kind: "append", Messages: []llm.Message{replaceSystemPrompt(state, sections, eligible)}}
	}

	var updates []RenderedSection
	for _, section := range eligible {
		committed, ok := previous[section.Name]
		if section.Kind == "retired" {
			updates = append(updates, section)
			continue
		}
		if !ok {
			if complete || len(section.Text) > 0 {
				updates = append(updates, section)
			}
			continue
		}
		if committed.Text != section.Text || committed.Order != section.Order {
			updates = append(updates, section)
		}
	}
	if len(updates) == 0 {
		return SystemAdmission{Kind: "append", Messages: []llm.Message{}}
	}
	if complete {
		return SystemAdmission{Kind: "append", Messages: []llm.Message{replaceSystemPrompt(state, sections, updates)}}
	}

	result := parts()
	for _, section := range updates {
		if section.Kind == "retired" {
			result.appendRetirement(section)
			continue
		}
		committed, ok := previous[section.Name]
		if !ok || committed.Text == section.Text {
			// New sections and order-only updates need no replacement notice.
			result.appendSection(section.committed(), nil)
			continue
		}
		notice := section.Replacement
		if notice == nil {
			text := fmt.Sprintf("The following replaces the earlier instructions from %s.", section.Name)
			if len(section.Text) == 0 {
				text = fmt.Sprintf("The earlier instructions from %s no longer apply.", section.Name)
			}
			notice = &text
		}
		result.appendSection(section.committed(), notice)
	}
	return SystemAdmission{Kind: "append", Messages: []llm.Message{result.message(false, false)}}
}

// replaceSystemPrompt: a whole-prompt replacement uses the full presentation
// for its supersession notice; the selected contributions supply its blocks.
func replaceSystemPrompt(state *SectionAdmissions, presentation, contributions []RenderedSection) llm.Message {
	result := parts()
	complete, hasInstructions := false, false
	for _, section := range presentation {
		if section.Complete {
			complete = true
		}
		if section.Kind == "active" && len(section.Text) > 0 {
			hasInstructions = true
		}
	}
	if len(state.Sections) > 0 {
		result.appendText(supersession(complete, hasInstructions))
	}
	for _, section := range contributions {
		if section.Kind == "retired" {
			result.appendRetirement(section)
			continue
		}
		if complete || len(section.Text) > 0 {
			result.appendSection(section.committed(), nil)
		}
	}
	return result.message(true, complete)
}

// rebuildSystemPrompt rebuilds only effective instructions; prior notices
// disappear with the old system nodes.
func rebuildSystemPrompt(previous map[string]CommittedSection, eligible []RenderedSection, complete bool) llm.Message {
	result := parts()
	for _, section := range eligible {
		if section.Kind == "retired" {
			continue
		}
		if _, ok := previous[section.Name]; complete || len(section.Text) > 0 || ok {
			result.appendSection(section.committed(), nil)
		}
	}
	return result.message(true, complete)
}
