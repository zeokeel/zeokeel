// Port of DSH packages/interaction/commands/src/index.ts.
//
// Plugin-owned human-command registry shared by interactive UI adapters.

package commands

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/util/crypto"
)

// ServiceName is the DSH Context property and Remote namespace (`ctx.commands`).
const ServiceName = "commands"

// Key resolves `ctx.commands`.
var Key = cordis.NewServiceKey[*CommandRuntime](ServiceName)

var (
	commandName = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
	// commandLine is DSH `/^\/([a-z][a-z0-9_-]*)(?=$|[\t\n\r ])/u` (RE2 has
	// no lookahead: the boundary is checked after the match).
	commandLine = regexp.MustCompile(`^/([a-z][a-z0-9_-]*)`)
)

// CommandFileReceiptResolver is the Host resolver for Session-scoped staged
// file-upload receipts; ok false when the receipt is unknown to agent.
type CommandFileReceiptResolver func(agent coreagent.Agent, receiptID string) (ref attachment.FileAttachmentRef, ok bool)

// CommandInvocation is passed to one registered command handler.
type CommandInvocation struct {
	// CommandID is the pairing id already written to this invocation's `command/run` event.
	CommandID CommandId
	// Agent is the exact agent whose UI received the command.
	Agent coreagent.Agent
	// RawInput is the exact text following the registered command name,
	// including separator whitespace.
	RawInput string
	// Attachments are the durably admitted image and file blocks, in
	// submission order; empty unless the definition declares
	// `input.attachments`. The handler owns their model-visible use.
	Attachments []llm.ContentBlock
	// Signal is the cancellation owned by the dispatching UI request.
	Signal context.Context
}

// CommandDefinition is a plugin-owned command registration.
type CommandDefinition struct {
	// DefinitionID is the stable plugin-owned identity; "" for none.
	DefinitionID CommandDefinitionId
	// Name is the lowercase command name without the leading slash.
	Name string
	// Description is the human-readable summary used in discovery UI.
	Description string
	// Input is the optional free-form input hint advertised to capable clients.
	Input *CommandInputDescriptor
	// RecordInput says whether `command/run` records rawInput; nil = true.
	RecordInput *bool
	// Handler executes against the receiving agent without sending the
	// command to the model. A returned error (or panic) fails the execution.
	Handler func(invocation CommandInvocation) (CommandResult, error)
}

// ParsedCommand is a syntactically valid slash command before registry
// resolution.
type ParsedCommand struct {
	// Name is the lowercase command name without the leading slash.
	Name string `json:"name"`
	// RawInput is the exact text following the command name.
	RawInput string `json:"rawInput"`
}

// ParseCommand parses an exact slash command without normalizing its
// trailing input; ok false when line is not a command.
func ParseCommand(line string) (ParsedCommand, bool) {
	match := commandLine.FindStringSubmatchIndex(line)
	if match == nil {
		return ParsedCommand{}, false
	}
	end := match[1]
	if end < len(line) && !strings.ContainsRune("\t\n\r ", rune(line[end])) {
		return ParsedCommand{}, false
	}
	return ParsedCommand{Name: line[match[2]:match[3]], RawInput: line[end:]}, true
}

type registeredCommand struct {
	definition CommandDefinition
	descriptor CommandDescriptor
}

// commandLayer holds all command registrations owned by one global or
// scoped layer.
type commandLayer struct {
	commands *scope.NamedEntries[*registeredCommand]
}

func newCommandLayer(key scope.ScopeKey) (*commandLayer, error) {
	return &commandLayer{commands: scope.NewNamedEntries[*registeredCommand](func(name string) error {
		if key == nil {
			return fmt.Errorf("command \"%s\" is already registered (for a per-agent variant, mount a command-injected plugin under that agent's `agent.ctx`)", name)
		}
		return fmt.Errorf(`command "%s" is already registered in this scope`, name)
	})}, nil
}

// IsEmpty implements scope.ScopeLayer.
func (l *commandLayer) IsEmpty() bool { return l.commands.IsEmpty() }

// normalizeDefinition rejects invalid command metadata before it can reach
// a UI protocol, and detaches it.
func normalizeDefinition(definition CommandDefinition) (*registeredCommand, error) {
	if !commandName.MatchString(definition.Name) {
		return nil, fmt.Errorf(`command name "%s" must match %s`, definition.Name, "/^[a-z][a-z0-9_-]*$/u")
	}
	if strings.TrimSpace(definition.Description) == "" {
		return nil, fmt.Errorf(`command "%s" description must not be empty`, definition.Name)
	}
	if definition.Handler == nil {
		return nil, fmt.Errorf(`command "%s" handler must be a function`, definition.Name)
	}
	if definition.Input != nil {
		if strings.TrimSpace(definition.Input.Hint) == "" {
			return nil, fmt.Errorf(`command "%s" input hint must not be empty`, definition.Name)
		}
		input := *definition.Input
		definition.Input = &input
	}
	if definition.RecordInput != nil {
		record := *definition.RecordInput
		definition.RecordInput = &record
	}
	descriptor := CommandDescriptor{DefinitionID: definition.DefinitionID, Name: definition.Name, Description: definition.Description}
	if definition.Input != nil {
		input := *definition.Input
		descriptor.Input = &input
	}
	return &registeredCommand{definition: definition, descriptor: descriptor}, nil
}

// normalizeResult validates and detaches a handler result at the registry
// boundary.
func normalizeResult(command string, result CommandResult) (CommandResult, error) {
	switch result.Kind {
	case KindSuccess:
		out := CommandResult{Kind: KindSuccess}
		if result.Text != nil {
			text := *result.Text
			out.Text = &text
		}
		if result.SourceEventSeq != nil {
			seq := *result.SourceEventSeq
			if seq < 0 || seq > 1<<53-1 {
				return CommandResult{}, fmt.Errorf(`command "%s" success sourceEventSeq must be a non-negative safe integer when supplied`, command)
			}
			out.SourceEventSeq = &seq
		}
		return out, nil
	case KindError:
		if result.Text == nil || strings.TrimSpace(*result.Text) == "" {
			return CommandResult{}, fmt.Errorf(`command "%s" error text must be a non-empty string`, command)
		}
		text := *result.Text
		return CommandResult{Kind: KindError, Text: &text}, nil
	case "":
		return CommandResult{}, fmt.Errorf(`command "%s" handler must return a CommandResult`, command)
	default:
		return CommandResult{}, fmt.Errorf(`command "%s" returned unknown result kind "%s"`, command, result.Kind)
	}
}

// abortError is the signal's cancellation cause (DSH abortError: the reason
// Error itself).
func abortError(signal context.Context) error {
	if cause := context.Cause(signal); cause != nil {
		return cause
	}
	return errors.New("command aborted")
}

// renderThrown renders a panic value (DSH String(value)).
func renderThrown(value any) string {
	if err, ok := value.(error); ok {
		return errorString(err)
	}
	return fmt.Sprint(value)
}

// errorString renders an error the way JS String(error) does.
func errorString(err error) string {
	name := "Error"
	var named interface{ ErrorName() string }
	if errors.As(err, &named) && named.ErrorName() != "" {
		name = named.ErrorName()
	}
	return name + ": " + err.Error()
}

// fileReceipts holds the optional resolver installed by the Session upload
// owner; handle identity stands in for DSH's resolver `===`.
type fileReceipts struct {
	mu       sync.Mutex
	resolver *CommandFileReceiptResolver
}

// CommandRuntime is the human-command registry. Plain-context definitions
// are global; definitions registered through a command-injected child of an
// agent context shadow globals for that agent.
type CommandRuntime struct {
	ctx    cordis.Context
	layers *scope.ScopedLayers[*commandLayer]

	seqMu        sync.Mutex
	commandSeq   int
	instanceTok  string
	fileReceipts fileReceipts
}

// NewCommandRuntime builds the registry owned by ctx (DSH constructor).
func NewCommandRuntime(ctx cordis.Context) (*CommandRuntime, error) {
	r := &CommandRuntime{ctx: ctx, instanceTok: crypto.RandomUUID()[:8]}
	layers, err := scope.NewScopedLayers(newCommandLayer, func() error {
		r.notifyChange()
		return nil
	})
	if err != nil {
		return nil, err
	}
	r.layers = layers
	return r, nil
}

// Register registers a global or calling-agent-scoped command into the
// layer of owner (the registering context, DSH's proxied `this.ctx`): an
// agent-scoped context registers a shadow for that agent alone. The
// returned disposer is the exact Cordis effect disposer that unregisters
// this definition.
func (r *CommandRuntime) Register(owner cordis.Context, definition CommandDefinition) (*cordis.Disposer, error) {
	registered, err := normalizeDefinition(definition)
	if err != nil {
		return nil, err
	}
	return r.layers.Effect(owner, func(layer *commandLayer) (func(), error) {
		return layer.commands.Insert(registered.definition.Name, registered)
	}, scope.EffectOptions{Label: "commands.register()"})
}

// RegisterFileReceiptResolver registers the sole authority that resolves
// staged file receipts for command submissions; the disposer removes this
// exact resolver.
func (r *CommandRuntime) RegisterFileReceiptResolver(resolver CommandFileReceiptResolver) (func(), error) {
	r.fileReceipts.mu.Lock()
	defer r.fileReceipts.mu.Unlock()
	if r.fileReceipts.resolver != nil {
		return nil, errors.New("commands: a file receipt resolver is already registered")
	}
	handle := &resolver
	r.fileReceipts.resolver = handle
	return func() {
		r.fileReceipts.mu.Lock()
		defer r.fileReceipts.mu.Unlock()
		if r.fileReceipts.resolver == handle {
			r.fileReceipts.resolver = nil
		}
	}, nil
}

func (r *CommandRuntime) resolveReceipt(agent coreagent.Agent, receiptID string) (attachment.FileAttachmentRef, bool) {
	r.fileReceipts.mu.Lock()
	handle := r.fileReceipts.resolver
	r.fileReceipts.mu.Unlock()
	if handle == nil {
		return attachment.FileAttachmentRef{}, false
	}
	return (*handle)(agent, receiptID)
}

// List lists the effective immutable command descriptors for one agent
// (the exact receiving agent and scoped-layer key), name-sorted after
// scoped shadowing (the `commands/list` Remote).
func (r *CommandRuntime) List(agent coreagent.Agent) []CommandDescriptor {
	view := r.view(agent)
	out := make([]CommandDescriptor, 0, len(view.Names))
	for _, name := range view.Names {
		out = append(out, detachDescriptor(view.Values[name].descriptor))
	}
	slices.SortFunc(out, func(left, right CommandDescriptor) int { return strings.Compare(left.Name, right.Name) })
	return out
}

func detachDescriptor(descriptor CommandDescriptor) CommandDescriptor {
	if descriptor.Input != nil {
		input := *descriptor.Input
		descriptor.Input = &input
	}
	return descriptor
}

// Find resolves one effective command definition (the scoped shadow or
// global definition).
func (r *CommandRuntime) Find(agent coreagent.Agent, name string) (CommandDefinition, bool) {
	command, ok := r.view(agent).Values[name]
	if !ok {
		return CommandDefinition{}, false
	}
	return command.definition, true
}

// Execute parses and executes a known command without sending it to the
// model (the `commands/execute` Remote).
//
// A resolved command's lifecycle is logged: `command/run` is appended before
// the handler is invoked and `command/done` after settlement (a failed or
// aborted handler settles as `kind: 'error'`). Both are direct log-only
// appends. Admission misses (syntax or unknown name) log nothing and return
// nil. A `command/run` append failure fails the execution loud; a
// `command/done` append failure on the failure path is contained.
//
// Attachment admission is enforced here: attachments sent to a command that
// does not declare `input.attachments`, an absent attachment store, and an
// exceeded image limit each settle as an error result before the handler
// runs. signal nil never aborts.
func (r *CommandRuntime) Execute(signal context.Context, agent coreagent.Agent, line string, submitted []CommandSubmitAttachment) (*CommandExecution, error) {
	if signal == nil {
		signal = context.Background()
	}
	parsed, ok := ParseCommand(line)
	if !ok {
		return nil, nil
	}
	command, ok := r.view(agent).Values[parsed.Name]
	if !ok {
		return nil, nil
	}
	if signal.Err() != nil {
		return nil, abortError(signal)
	}
	commandID := r.mintCommandID()
	sess := agent.Session()
	run := CommandRunData{CommandID: commandID, Name: parsed.Name, Source: CommandSource{Kind: "user"}}
	if command.definition.RecordInput == nil || *command.definition.RecordInput {
		args := parsed.RawInput
		run.Args = &args
	}
	if _, err := sess.Append(EventCommandRun, run, nil); err != nil {
		return nil, err
	}
	settle := func(result CommandResult) (*CommandExecution, error) {
		done := CommandDoneData{CommandID: commandID, Kind: result.Kind, Text: result.Text}
		if result.Kind == KindSuccess {
			done.SourceEventSeq = result.SourceEventSeq
		}
		if _, err := sess.Append(EventCommandDone, done, nil); err != nil {
			return nil, err
		}
		return &CommandExecution{CommandID: commandID, Result: result}, nil
	}
	attachments := []llm.ContentBlock{}
	if len(submitted) > 0 {
		if command.definition.Input == nil || !command.definition.Input.Attachments {
			return settle(Failure(fmt.Sprintf("/%s does not accept attachments", parsed.Name)))
		}
		store, ok := r.ctx.Get(attachment.Key)
		if !ok || store == nil {
			return settle(Failure(fmt.Sprintf("/%s: attachments are unavailable because no attachment store is composed", parsed.Name)))
		}
		admitted, err := admitCommandAttachments(store, submitted, func(receiptID string) (attachment.FileAttachmentRef, bool) {
			return r.resolveReceipt(agent, receiptID)
		})
		if err != nil {
			var attachmentError *attachment.AttachmentError
			if errors.As(err, &attachmentError) {
				return settle(Failure(attachmentError.Message))
			}
			r.settleThrown(sess, parsed.Name, commandID, err)
			return nil, err
		}
		// Cancellation must be honored BEFORE the handler runs: admission may
		// block on slow storage, and a handler entered after the caller
		// cancelled would mutate state the retrying caller then duplicates.
		if signal.Err() != nil {
			cancelled := abortError(signal)
			r.settleThrown(sess, parsed.Name, commandID, cancelled)
			return nil, cancelled
		}
		attachments = admitted
	}
	invocation := CommandInvocation{CommandID: commandID, Agent: agent, RawInput: parsed.RawInput, Attachments: attachments, Signal: signal}
	output, err := withAbort(signal, func() (CommandResult, error) { return command.definition.Handler(invocation) })
	var result CommandResult
	if err == nil {
		result, err = normalizeResult(parsed.Name, output)
	}
	if err != nil {
		r.settleThrown(sess, parsed.Name, commandID, err)
		return nil, err
	}
	return settle(result)
}

type handlerOutcome struct {
	result CommandResult
	err    error
}

// withAbort runs handler and stops awaiting it once signal aborts (an
// uncooperative handler keeps running on its own goroutine). A panic
// becomes the handler's error; a non-error panic value is wrapped as DSH
// wraps a non-Error rejection.
func withAbort(signal context.Context, handler func() (CommandResult, error)) (CommandResult, error) {
	if signal.Err() != nil {
		return CommandResult{}, abortError(signal)
	}
	done := make(chan handlerOutcome, 1)
	go func() {
		var outcome handlerOutcome
		defer func() {
			if recovered := recover(); recovered != nil {
				if err, ok := recovered.(error); ok {
					outcome = handlerOutcome{err: err}
				} else {
					outcome = handlerOutcome{err: fmt.Errorf("command handler rejected with a non-Error value: %s", renderThrown(recovered))}
				}
			}
			done <- outcome
		}()
		outcome.result, outcome.err = handler()
	}()
	select {
	case outcome := <-done:
		if signal.Err() != nil {
			return CommandResult{}, abortError(signal)
		}
		return outcome.result, outcome.err
	case <-signal.Done():
		return CommandResult{}, abortError(signal)
	}
}

// settleThrown is the contained `command/done` error append for a failed
// handler or admission failure.
func (r *CommandRuntime) settleThrown(sess *session.Session, command string, commandID CommandId, failure error) {
	text := failure.Error()
	if _, err := sess.Append(EventCommandDone, CommandDoneData{CommandID: commandID, Kind: KindError, Text: &text}, nil); err != nil {
		r.ctx.Logger().Warn(fmt.Sprintf(`command "%s": command/done append failed: %s`, command, errorString(err)), nil)
	}
}

// mintCommandID mints the next pairing id (monotonic; instance-token
// prefixed so a resumed log never repeats one).
func (r *CommandRuntime) mintCommandID() CommandId {
	r.seqMu.Lock()
	defer r.seqMu.Unlock()
	r.commandSeq++
	return CommandId(fmt.Sprintf("cmd-%s-%d", r.instanceTok, r.commandSeq))
}

// view resolves global definitions followed by exact scoped shadows.
func (r *CommandRuntime) view(agent coreagent.Agent) *scope.Merged[*registeredCommand] {
	var key scope.ScopeKey
	if agent != nil {
		key = agent
	}
	return scope.Merge(r.layers, key, func(layer *commandLayer) *scope.NamedEntries[*registeredCommand] { return layer.commands })
}

// notifyChange notifies every registry observer without making UI refresh
// load-bearing (the kernel contains and logs listener panics).
func (r *CommandRuntime) notifyChange() {
	r.ctx.Emit(EventChange)
}

// admitCommandAttachments admits a mixed command batch and restores its
// original image/file order.
func admitCommandAttachments(store attachment.AttachmentStore, attachments []CommandSubmitAttachment, resolveFileReceipt func(receiptID string) (attachment.FileAttachmentRef, bool)) ([]llm.ContentBlock, error) {
	files := map[string]attachment.FileAttachmentRef{}
	for _, item := range attachments {
		if item.Type != "file" {
			continue
		}
		if _, seen := files[item.ReceiptID]; seen {
			continue
		}
		file, ok := resolveFileReceipt(item.ReceiptID)
		if !ok {
			return nil, attachment.NewAttachmentError("File upload receipt is unknown for this session.", "ATTACHMENT_NOT_FOUND", nil)
		}
		files[item.ReceiptID] = file
	}
	var images []attachment.EncodedImageAttachment
	for _, item := range attachments {
		if item.Type != "image" {
			continue
		}
		images = append(images, attachment.EncodedImageAttachment{MediaType: item.MediaType, Data: item.Data, Name: item.Name})
	}
	var refs []attachment.ImageAttachmentRef
	if len(images) > 0 {
		admitted, err := attachment.AdmitEncodedImages(store, images)
		if err != nil {
			return nil, err
		}
		refs = admitted
	}
	blocks := make([]llm.ContentBlock, 0, len(attachments))
	imageIndex := 0
	for _, item := range attachments {
		if item.Type == "image" {
			blocks = append(blocks, llm.ImageBlock(refs[imageIndex]))
			imageIndex++
			continue
		}
		blocks = append(blocks, llm.FileBlock(files[item.ReceiptID]))
	}
	return blocks, nil
}

// --- Remote surface ---

type listArgs struct {
	Agent coreagent.Agent `remote:"agent,lookup"`
}

type executeArgs struct {
	Agent                coreagent.Agent           `remote:"agent,lookup"`
	Line                 string                    `remote:"line"`
	SubmittedAttachments []CommandSubmitAttachment `remote:"submittedAttachments"`
}

// Plugin is the `@deepseek-ai/dsh-commands` Loader row: it provides
// `ctx.commands` and the `commands/*` Remote methods.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "commands" }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	runtime, err := NewCommandRuntime(ctx)
	if err != nil {
		return err
	}
	if _, err := gateway.Register(ctx, commandRuntimeMethods...); err != nil {
		return err
	}
	_, err = ctx.Provide(Key, runtime)
	return err
}

// commandRuntimeOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func commandRuntimeOf(inv *gateway.Invocation) *CommandRuntime {
	return gateway.MustReceiver[*CommandRuntime](inv)
}

// commandRuntimeMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
// commandRuntimeService is the option every method here carries: the Cordis key
// checked (and resolved) at call time.
var commandRuntimeService = gateway.WithService(ServiceName)

var commandRuntimeMethods = []gateway.Method{
	gateway.Unary(ServiceName, "list", func(inv *gateway.Invocation, args listArgs) ([]CommandDescriptor, error) {
		return commandRuntimeOf(inv).List(args.Agent), nil
	}, gateway.WithService(ServiceName)),
	gateway.Unary(ServiceName, "execute", func(inv *gateway.Invocation, args executeArgs) (any, error) {
		execution, err := commandRuntimeOf(inv).Execute(inv.Signal, args.Agent, args.Line, args.SubmittedAttachments)
		if err != nil || execution == nil {
			return nil, err
		}
		return execution, nil
	}, gateway.WithService(ServiceName), gateway.WithCancellation()),
}

func init() { gateway.Declare(PackageName, commandRuntimeMethods...) }
