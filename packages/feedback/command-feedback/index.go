// Port of DSH packages/feedback/command-feedback/src/index.ts.
//
// Session feedback: the `feedback/record` event, its command-independent
// producer, the `sessionFeedback` Host Remote a product surface records
// through, and the human-facing `/feedback` command. Recording appends one
// authoritative log-only event and does not start model work. The append is
// eager but unflushed, so acknowledgement reports that the entry is logged,
// not that it reached disk.

package commandfeedback

import (
	"fmt"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/session"
	anonymoususerid "github.com/zeokeel/zeokeel/packages/identity/anonymous-user-id"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
)

// FEEDBACK_CATEGORIES is every feedback category in the order product
// surfaces present them; each surface owns its localized labels.
var FEEDBACK_CATEGORIES = []FeedbackCategory{
	"task-result",
	"instruction-following",
	"product-interaction",
	"service-stability",
	"resource-cost",
	"security-privacy-permission",
	"other",
}

// Name is DSH `export const name`.
const Name = "command-feedback"

// ServiceName is the `sessionFeedback` Host Remote service.
const ServiceName = "sessionFeedback"

// Key resolves `ctx.sessionFeedback`.
var Key = cordis.NewServiceKey[*SessionFeedbackService](ServiceName)

const usage = "Usage: /feedback <text>"

// anonymousUserID is the harness home's anonymous user id (a test seam for
// DSH's module mock).
var anonymousUserID = func() string {
	return string(anonymoususerid.GetOrCreateAnonymousUserID(anonymoususerid.Options{}))
}

// RecordFeedback records feedback independently of any UI trigger.
// Surrounding whitespace is discarded and a blank text is recorded as
// absent; an entry with neither text nor category is still recorded.
func RecordFeedback(s *session.Session, entry FeedbackRecord) error {
	record := FeedbackRecord{Category: entry.Category}
	if entry.Text != nil {
		if text := strings.TrimSpace(*entry.Text); text != "" {
			record.Text = &text
		}
	}
	_, err := s.Append(EventRecord, record, nil)
	return err
}

// executeFeedbackCommand validates, records, and acknowledges one feedback
// entry. Returning an error result leaves no `feedback/record` event.
func executeFeedbackCommand(invocation commands.CommandInvocation) (commands.CommandResult, error) {
	if strings.TrimSpace(invocation.RawInput) == "" {
		return commands.Failure("Feedback text is required. " + usage), nil
	}
	sess := invocation.Agent.Session()
	raw := invocation.RawInput
	if err := RecordFeedback(sess, FeedbackRecord{Text: &raw}); err != nil {
		return commands.CommandResult{}, err
	}
	return commands.Success(fmt.Sprintf("Feedback recorded for session %s\nAnonymous user: %s.", sess.ID(), anonymousUserID())), nil
}

// SessionFeedbackService is the Host Remote through which a product surface
// records a Session-level remark.
type SessionFeedbackService struct {
	sessions *session.SessionStore
}

// Record records one remark on a live Session (the `sessionFeedback/record`
// Remote); `session-not-found` when no live Session carries the id.
func (s *SessionFeedbackService) Record(request SessionFeedbackRecordRequest) (SessionFeedbackRecordResult, error) {
	sess, ok := s.sessions.Get(request.SessionID)
	if !ok || sess == nil {
		return SessionFeedbackRecordResult{Error: &SessionFeedbackSessionNotFound{Code: "session-not-found", SessionID: request.SessionID}}, nil
	}
	if err := RecordFeedback(sess, FeedbackRecord{Text: request.Text, Category: request.Category}); err != nil {
		return SessionFeedbackRecordResult{}, err
	}
	return SessionFeedbackRecordResult{OK: true, Value: &SessionFeedbackRecordValue{Recorded: true}}, nil
}

type recordArgs struct {
	Request SessionFeedbackRecordRequest `remote:"request"`
}

// servicePlugin mounts SessionFeedbackService (DSH `static inject = ['sessions']`).
type servicePlugin struct{}

func (servicePlugin) Name() string     { return "SessionFeedbackService" }
func (servicePlugin) Inject() []string { return []string{session.ServiceName} }

func (servicePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	sessions, _ := ctx.Get(session.Key)
	service := &SessionFeedbackService{sessions: sessions}
	if _, err := ctx.Provide(Key, service); err != nil {
		return err
	}
	_, err := gateway.Register(ctx, sessionFeedbackMethods...)
	return err
}

// Plugin is the `@deepseek-ai/dsh-command-feedback` Loader row: it registers
// the global `/feedback` command and mounts the `sessionFeedback` Remote.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is DSH `export const inject = ['commands']`.
func (*Plugin) Inject() []string { return []string{commands.ServiceName} }

// Activate implements cordis.Plugin (DSH `apply`).
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	if _, err := ctx.Plugin(servicePlugin{}, nil); err != nil {
		return err
	}
	runtime, _ := ctx.Get(commands.Key)
	recordInput := false
	_, err := runtime.Register(ctx, commands.CommandDefinition{
		DefinitionID: commands.CommandDefinitionId(PackageName),
		Name:         "feedback",
		Description:  "Record feedback about this session",
		Input:        &commands.CommandInputDescriptor{Hint: "<text>"},
		RecordInput:  &recordInput,
		Handler:      executeFeedbackCommand,
	})
	return err
}

// sessionFeedbackOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func sessionFeedbackOf(inv *gateway.Invocation) *SessionFeedbackService {
	return gateway.MustReceiver[*SessionFeedbackService](inv)
}

// sessionFeedbackMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var sessionFeedbackMethods = []gateway.Method{
	gateway.Unary(ServiceName, "record", func(inv *gateway.Invocation, args recordArgs) (SessionFeedbackRecordResult, error) {
		return sessionFeedbackOf(inv).Record(args.Request)
	}, gateway.WithService(ServiceName)),
}

func init() { gateway.Declare(PackageName, sessionFeedbackMethods...) }
