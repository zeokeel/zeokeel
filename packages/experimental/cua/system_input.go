// Port of DSH packages/experimental/cua/src/system-input.ts.
//
// Session approval for explicit system input, shared by capable CUA
// providers.

package cua

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	userquestions "github.com/zeokeel/zeokeel/packages/interaction/user-questions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// noticeSource is a `{ kind, form: 'notice', summary }` message source.
func noticeSource(kind, summary string) llm.MessageSource {
	var raw bytes.Buffer
	encoder := json.NewEncoder(&raw)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(struct {
		Kind    string `json:"kind"`
		Form    string `json:"form"`
		Summary string `json:"summary"`
	}{kind, llm.ContextFormNotice, summary})
	return llm.MessageSource{Kind: kind, Raw: bytes.TrimSpace(raw.Bytes())}
}

type systemInputDecision int

const (
	systemInputUnknown systemInputDecision = iota
	systemInputAsking
	systemInputGranted
	systemInputDenied
)

// SystemInputControl scopes access to the live Session; it never grants
// application access.
type SystemInputControl struct {
	ctx             cordis.Context
	requireApproval bool
	mu              sync.Mutex
	decisions       map[agent.Agent]systemInputDecision
}

// NewSystemInputControl builds the per-Session approval owner.
func NewSystemInputControl(ctx cordis.Context, requireApproval bool) *SystemInputControl {
	return &SystemInputControl{ctx: ctx, requireApproval: requireApproval, decisions: map[agent.Agent]systemInputDecision{}}
}

// systemInputRoute is the per-call route and any approval required before
// dispatch.
type systemInputRoute struct {
	useSystemInput bool
	prepare        func(signal context.Context) error
}

// Resolve selects the per-call route for agent; requested is whether the
// caller explicitly requested system input.
func (s *SystemInputControl) Resolve(owner agent.Agent, requested bool) (systemInputRoute, error) {
	if !requested {
		return systemInputRoute{}, nil
	}
	if owner.Session().Header().Origin == session.OriginSubagent {
		return systemInputRoute{}, NewNativeError("SYSTEM_INPUT_UNAVAILABLE", "Delegated tasks cannot control the system keyboard or mouse. Use a window-directed action or report the required system input to the main task.", nil)
	}
	s.mu.Lock()
	granted := s.decisions[owner] == systemInputGranted
	s.mu.Unlock()
	if !s.requireApproval || granted {
		return systemInputRoute{useSystemInput: true}, nil
	}
	return systemInputRoute{useSystemInput: true, prepare: func(signal context.Context) error { return s.approve(owner, signal) }}, nil
}

func (s *SystemInputControl) approve(owner agent.Agent, signal context.Context) error {
	if err := throwIfAborted(signal); err != nil {
		return err
	}
	s.mu.Lock()
	decision := s.decisions[owner]
	if decision == systemInputAsking {
		s.mu.Unlock()
		return NewNativeError("SYSTEM_INPUT_PENDING", "Wait for the outstanding system input request", nil)
	}
	if decision == systemInputUnknown {
		questions, ok := cordis.Get(s.ctx, userquestions.Key)
		if !ok || questions == nil {
			s.mu.Unlock()
			return NewNativeError("SYSTEM_INPUT_APPROVAL_UNAVAILABLE", "No human answerer is available for system input", nil)
		}
		s.decisions[owner] = systemInputAsking
		s.mu.Unlock()
		const id = "cua-system-input"
		approve := applicationAccessDisplay.Approve["en"]
		const reject = "Deny"
		detail := systemInputControlPrompt.Detail["en"]
		result, err := questions.Ask(userquestions.AskUserQuestionRequest{Agent: owner, Signal: signal, Questions: []userquestions.AskUserQuestionItem{{
			ID: id, Question: systemInputControlPrompt.Question["en"], Detail: &detail,
			Options: []userquestions.AskUserQuestionOption{{Label: approve}, {Label: reject}},
			Intent: &userquestions.AskUserQuestionIntent{Kind: userquestions.IntentApproval, Approve: approve, Reject: reject,
				Display: &userquestions.IntentDisplay{Question: systemInputControlPrompt.Question, Detail: systemInputControlPrompt.Detail,
					Approve: applicationAccessDisplay.Approve}},
		}}})
		if err == nil {
			err = throwIfAborted(signal)
		}
		s.mu.Lock()
		if err != nil {
			delete(s.decisions, owner)
			s.mu.Unlock()
			if userQuestionCode(err) == "ASK_CANCELLED" {
				return NewNativeError("SYSTEM_INPUT_APPROVAL_CANCELLED", "The system input request was dismissed. Continue without system input unless the user asks to reconsider", err)
			}
			return err
		}
		granted := len(result.Answers) == 1 && result.Answers[0].ID == id &&
			(result.Answers[0].Custom == nil || strings.TrimSpace(*result.Answers[0].Custom) == "") &&
			len(result.Answers[0].Selected) == 1 && result.Answers[0].Selected[0] == approve
		decision = systemInputDenied
		if granted {
			decision = systemInputGranted
		}
		s.decisions[owner] = decision
	}
	s.mu.Unlock()
	if decision != systemInputGranted {
		return NewNativeError("SYSTEM_INPUT_DENIED", "The user declined system input for this session. No input was sent. Use non-system actions.", nil)
	}
	return nil
}
