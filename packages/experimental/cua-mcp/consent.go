// Port of DSH packages/experimental/cua-mcp/src/consent.ts.
//
// Consent answerer for the connection's Agent: unattended approval or MCP
// elicitation.

package cuamcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	userquestions "github.com/zeokeel/zeokeel/packages/interaction/user-questions"
)

// ConsentMode says who decides application and pointer consent for the
// connection's Agent.
type ConsentMode string

// The consent modes.
const (
	ConsentAllow  ConsentMode = "allow"
	ConsentElicit ConsentMode = "elicit"
)

// CONSENT_MODES are every consent mode, in the order the configuration
// documents them.
var CONSENT_MODES = []ConsentMode{ConsentAllow, ConsentElicit}

// ElicitationClient is the MCP client side of an elicitation round trip.
type ElicitationClient interface {
	// SupportsElicitation reports whether the connected client declared the
	// `elicitation` capability.
	SupportsElicitation() bool
	// Elicit asks the client to collect one decision from its user: message
	// is the question and detail, labels the offered answers in display
	// order, signal (nil = none) cancels the pending request.
	Elicit(message string, labels []string, signal context.Context) (ElicitResult, error)
}

// labelsOf returns the option labels of one question, in display order.
func labelsOf(question userquestions.AskUserQuestionItem) []string {
	labels := []string{}
	for _, option := range question.Options {
		labels = append(labels, option.Label)
	}
	return labels
}

// ApproveAll answers CUA approval questions without a human: the label each
// intent approves. It returns nil when a question is not an approval decision.
func ApproveAll(questions []userquestions.AskUserQuestionItem) *userquestions.AskUserQuestionAnswer {
	answers := []userquestions.AskUserQuestionAnswerItem{}
	for _, question := range questions {
		if question.Intent == nil || question.Intent.Kind != userquestions.IntentApproval {
			return nil
		}
		answers = append(answers, userquestions.AskUserQuestionAnswerItem{ID: question.ID, Selected: []string{question.Intent.Approve}})
	}
	return &userquestions.AskUserQuestionAnswer{Answers: answers}
}

// jsonString is JSON.stringify of a string or string list.
func jsonString(value any) string {
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return string(bytes.TrimSuffix(encoded.Bytes(), []byte("\n")))
}

// ElicitAnswer forwards one question to the MCP client as a form
// elicitation and translates its outcome. Decline selects the rejecting
// label of an approval question; cancel aborts the ask the way a dismissed
// card does (a UserQuestionError with code `ASK_CANCELLED`), so the provider
// records a denial for this Agent. A client without elicitation, or one that
// accepts without an offered label, fails.
func ElicitAnswer(client ElicitationClient, question userquestions.AskUserQuestionItem, signal context.Context) (userquestions.AskUserQuestionAnswerItem, error) {
	if !client.SupportsElicitation() {
		return userquestions.AskUserQuestionAnswerItem{}, fmt.Errorf("%s", "The connected MCP client does not support elicitation, so nobody can grant this request; "+
			"start the server with DSH_CUA_CONSENT=allow to grant application and pointer access without a human")
	}
	labels := labelsOf(question)
	message := question.Question
	if question.Detail != nil {
		message = question.Question + "\n\n" + *question.Detail
	}
	result, err := client.Elicit(message, labels, signal)
	if err != nil {
		return userquestions.AskUserQuestionAnswerItem{}, err
	}
	switch result.Action {
	case "accept":
		decision, ok := result.Content["decision"].(string)
		offered := false
		for _, label := range labels {
			if ok && label == decision {
				offered = true
			}
		}
		if !offered {
			return userquestions.AskUserQuestionAnswerItem{}, fmt.Errorf("The MCP client accepted the consent request without one of the offered answers: %s", jsonString(labels))
		}
		return userquestions.AskUserQuestionAnswerItem{ID: question.ID, Selected: []string{decision}}, nil
	case "decline":
		if question.Intent != nil && question.Intent.Kind == userquestions.IntentApproval {
			return userquestions.AskUserQuestionAnswerItem{ID: question.ID, Selected: []string{question.Intent.Reject}}, nil
		}
		return userquestions.AskUserQuestionAnswerItem{}, userquestions.NewUserQuestionError("The MCP client declined the request", "ASK_CANCELLED", nil)
	case "cancel":
		return userquestions.AskUserQuestionAnswerItem{}, userquestions.NewUserQuestionError("The MCP client cancelled the request", "ASK_CANCELLED", nil)
	default:
		return userquestions.AskUserQuestionAnswerItem{}, fmt.Errorf("unknown elicitation action %s", result.Action)
	}
}

// ConsentAnswerer is a user-questions waterfall listener bound to one
// connection's Agent.
type ConsentAnswerer func(request userquestions.AskUserQuestionRequestEvent, next func() (userquestions.AskUserQuestionAnswer, error)) (userquestions.AskUserQuestionAnswer, error)

// CreateConsentAnswerer builds the answerer for one connection. Requests of
// other Agents, and non-approval questions in `allow` mode, delegate to the
// next answerer.
func CreateConsentAnswerer(mode ConsentMode, owns func(agent coreagent.Agent) bool, client ElicitationClient) ConsentAnswerer {
	return func(request userquestions.AskUserQuestionRequestEvent, next func() (userquestions.AskUserQuestionAnswer, error)) (userquestions.AskUserQuestionAnswer, error) {
		if !owns(request.Agent) {
			return next()
		}
		if mode == ConsentAllow {
			if answer := ApproveAll(request.Questions); answer != nil {
				return *answer, nil
			}
			return next()
		}
		answers := []userquestions.AskUserQuestionAnswerItem{}
		for _, question := range request.Questions {
			answer, err := ElicitAnswer(client, question, request.Signal)
			if err != nil {
				return userquestions.AskUserQuestionAnswer{}, err
			}
			answers = append(answers, answer)
		}
		return userquestions.AskUserQuestionAnswer{Answers: answers}, nil
	}
}
