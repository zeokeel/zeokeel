// Port of DSH packages/test-support/agent-loop-testkit/src/inbox.ts.
//
// Process-local mutable Inbox stub and the fail-fast unsupported placeholder.
// Neither owns a Session projection or durable event implementation.

package agentlooptestkit

import (
	"errors"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// inboxStub is an in-memory Inbox backed by two process-local slices.
type inboxStub struct {
	nextTurn []llm.Message
	nextStep []llm.Message
}

// CreateInboxStub creates a mutable in-memory Inbox stub for tests that
// exercise only the public queue operations. Durable events, projection
// validation, and live Inbox notifications require a real Agent created by the
// AgentLoop test harness.
func CreateInboxStub() coreagent.Inbox { return &inboxStub{} }

// NextTurn implements coreagent.Inbox.
func (s *inboxStub) NextTurn() []llm.Message { return s.nextTurn }

// NextStep implements coreagent.Inbox.
func (s *inboxStub) NextStep() []llm.Message { return s.nextStep }

// queue returns the pending slice for target.
func (s *inboxStub) queue(target coreagent.InboxTarget) *[]llm.Message {
	if target == coreagent.NextStep {
		return &s.nextStep
	}
	return &s.nextTurn
}

// locate finds one pending message across both queues.
func (s *inboxStub) locate(messageID llm.MessageID) (coreagent.InboxTarget, int, bool) {
	for _, target := range []coreagent.InboxTarget{coreagent.NextTurn, coreagent.NextStep} {
		for index, message := range *s.queue(target) {
			if message.ID == messageID {
				return target, index, true
			}
		}
	}
	return "", 0, false
}

// Clear implements coreagent.Inbox: next-step before next-turn, as DSH does.
func (s *inboxStub) Clear() error {
	s.nextStep = nil
	s.nextTurn = nil
	return nil
}

// Append implements coreagent.Inbox.
func (s *inboxStub) Append(target coreagent.InboxTarget, message llm.Message) error {
	queue := s.queue(target)
	*queue = append(*queue, message)
	return nil
}

// Prepend implements coreagent.Inbox.
func (s *inboxStub) Prepend(target coreagent.InboxTarget, message llm.Message) error {
	queue := s.queue(target)
	*queue = append([]llm.Message{message}, *queue...)
	return nil
}

// Replace implements coreagent.Inbox.
func (s *inboxStub) Replace(messageID llm.MessageID, newMessage llm.Message) (bool, error) {
	target, index, ok := s.locate(messageID)
	if !ok {
		return false, nil
	}
	(*s.queue(target))[index] = newMessage
	return true, nil
}

// Remove implements coreagent.Inbox.
func (s *inboxStub) Remove(messageID llm.MessageID) (bool, error) {
	target, index, ok := s.locate(messageID)
	if !ok {
		return false, nil
	}
	queue := s.queue(target)
	*queue = append((*queue)[:index:index], (*queue)[index+1:]...)
	return true, nil
}

// Splice implements coreagent.Inbox with ECMAScript Array.prototype.splice
// semantics (negative start counts from the end; both bounds clamp).
func (s *inboxStub) Splice(target coreagent.InboxTarget, start, deleteCount int, inserted []llm.Message) ([]llm.Message, error) {
	queue := s.queue(target)
	length := len(*queue)
	actualStart := start
	if actualStart < 0 {
		actualStart = length + actualStart
		if actualStart < 0 {
			actualStart = 0
		}
	} else if actualStart > length {
		actualStart = length
	}
	if deleteCount < 0 {
		deleteCount = 0
	}
	if deleteCount > length-actualStart {
		deleteCount = length - actualStart
	}
	removed := append([]llm.Message{}, (*queue)[actualStart:actualStart+deleteCount]...)
	next := make([]llm.Message, 0, length-deleteCount+len(inserted))
	next = append(next, (*queue)[:actualStart]...)
	next = append(next, inserted...)
	next = append(next, (*queue)[actualStart+deleteCount:]...)
	*queue = next
	return removed, nil
}

// errUnsupportedInbox is the DSH unsupported-Inbox mutation message.
var errUnsupportedInbox = errors.New("this test Agent does not support Inbox mutations")

// unsupportedInbox is a fail-fast Inbox placeholder.
type unsupportedInbox struct{}

// UnsupportedInbox creates an unsupported Inbox placeholder for Agent stubs
// whose tests do not exercise Inbox behavior: the pending lists are empty and
// every mutation panics with DSH's message.
func UnsupportedInbox() coreagent.Inbox { return unsupportedInbox{} }

// rejectMutation panics with the DSH unsupported-Inbox message (Go's closest
// equivalent of DSH's `throw`).
func rejectMutation() { panic(errUnsupportedInbox) }

// NextTurn implements coreagent.Inbox.
func (unsupportedInbox) NextTurn() []llm.Message { return []llm.Message{} }

// NextStep implements coreagent.Inbox.
func (unsupportedInbox) NextStep() []llm.Message { return []llm.Message{} }

// Clear implements coreagent.Inbox.
func (unsupportedInbox) Clear() error { rejectMutation(); return nil }

// Append implements coreagent.Inbox.
func (unsupportedInbox) Append(coreagent.InboxTarget, llm.Message) error {
	rejectMutation()
	return nil
}

// Prepend implements coreagent.Inbox.
func (unsupportedInbox) Prepend(coreagent.InboxTarget, llm.Message) error {
	rejectMutation()
	return nil
}

// Replace implements coreagent.Inbox.
func (unsupportedInbox) Replace(llm.MessageID, llm.Message) (bool, error) {
	rejectMutation()
	return false, nil
}

// Remove implements coreagent.Inbox.
func (unsupportedInbox) Remove(llm.MessageID) (bool, error) { rejectMutation(); return false, nil }

// Splice implements coreagent.Inbox.
func (unsupportedInbox) Splice(coreagent.InboxTarget, int, int, []llm.Message) ([]llm.Message, error) {
	rejectMutation()
	return nil, nil
}
