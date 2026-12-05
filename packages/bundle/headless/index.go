// Port of DSH packages/bundle/headless/src/index.ts.
//
// One-shot direct Agent driver: create one Agent through the core registry (or
// adopt the exact Session a `--session-id` names), drive the task to quiescence,
// stream provider reasoning to stderr, flush the Session, print the final
// assistant text to stdout, and exit.

package headless

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/third_party/schemastery"

	cmdline "github.com/zeokeel/zeokeel/packages/boot/cmdline"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	agentdefaultmodel "github.com/zeokeel/zeokeel/packages/core/agent-default-model"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	permissionpresets "github.com/zeokeel/zeokeel/packages/interaction/permission-presets"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	agentpresetregistry "github.com/zeokeel/zeokeel/packages/preset/agent-preset-registry"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	subagent "github.com/zeokeel/zeokeel/packages/subagent/subagent"
)

// Config is the runner's plugin config: the task and run options resolved from
// this app's injected provider service.
type Config struct {
	// Task is the prompt text for the single run ("" = read stdin).
	Task string
	// SessionID is the exact Session identity to adopt ("" = a fresh random
	// identity).
	SessionID string
	// JSON selects the machine-readable event stream.
	JSON bool
	// PermissionMode is the permission preset applied before the task.
	PermissionMode string
	// ApprovalPolicy is the approval behavior applied after preset selection.
	ApprovalPolicy userapproval.ApprovalPolicy
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("task", schemastery.String()),
	schemastery.Field("sessionId", schemastery.String()),
	schemastery.Field("json", schemastery.Boolean()),
	schemastery.Field("permissionMode", schemastery.String()),
	schemastery.Field("approvalPolicy", schemastery.Union(
		schemastery.Const(string(userapproval.PolicyAsk)),
		schemastery.Const(string(userapproval.PolicyNever)),
	)),
)

// IO are the process streams the runner reads and writes.
type IO struct {
	Stdout io.Writer
	Stderr io.Writer
	ReadIn func() (string, error)
	Exit   func(code int)
}

// RunnerInternals are the process streams the runner reads and writes; tests
// substitute captures.
var RunnerInternals = IO{
	Stdout: os.Stdout,
	Stderr: os.Stderr,
	ReadIn: func() (string, error) {
		data, err := io.ReadAll(os.Stdin)
		return string(data), err
	},
	Exit: os.Exit,
}

// SetRunnerInternals replaces the runner streams and returns a restore func.
func SetRunnerInternals(replacement IO) (restore func()) {
	previous := RunnerInternals
	RunnerInternals = replacement
	return func() { RunnerInternals = previous }
}

// Plugin is the `headless-runner` row.
type Plugin struct {
	// Hooks are the Go-only process effects; nil uses RunnerInternals and the
	// launcher's appExit service.
	Hooks *IO
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "headless-runner" }

// Inject is DSH `static inject = ['agentDefaultModel','agents','sessions']`.
func (*Plugin) Inject() []string {
	return []string{agentdefaultmodel.ServiceName, coreagent.ServiceName, session.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate mounts the one-shot direct driver.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	// Read through the global service store: appExit is an optional host value,
	// never an injected dependency.
	exit := p.exit(ctx)
	if exit == nil {
		return errors.New("headless-runner: the launcher must provide ctx.appExit before the tree mounts")
	}
	ioStreams := RunnerInternals
	if p.Hooks != nil {
		ioStreams = *p.Hooks
	}
	ioStreams.Exit = exit
	// The activation context is only valid while Activate runs; the driver keeps
	// creating fiber effects (subscriptions) after it, so it runs on the fiber's
	// settled context instead. Racing activation would otherwise fail with
	// "cannot create effect on inactive context".
	fiber := ctx.Fiber()
	go func() {
		driverCtx := ctx
		if fiber != nil {
			_ = fiber.AwaitSettled()
			if settled, ok := fiber.Context(); ok {
				driverCtx = settled
			}
		}
		if err := runOnce(driverCtx, config, ioStreams); err != nil {
			fail(ioStreams, err, config.JSON)
		}
	}()
	return nil
}

// exit resolves the launcher's bounded exit request.
func (p *Plugin) exit(ctx cordis.Context) func(code int) {
	if p.Hooks != nil && p.Hooks.Exit != nil {
		return p.Hooks.Exit
	}
	service, ok := cordis.Get(ctx, cmdline.AppExitKey)
	if ok && service != nil {
		return service
	}
	return nil
}

// runOutcome is the folded state of one owned run interval.
type runOutcome struct {
	// started reports whether the interval has opened a turn.
	started bool
	text    string
	reason  *session.TurnEndReason
}

// summarize folds one event of the interval that starts at firstSeq.
func summarize(outcome *runOutcome, firstSeq session.SessionLogOffset, event session.SessionEvent) {
	if session.SessionLogOffset(event.Seq) < firstSeq {
		return
	}
	if event.Type == session.EventTurnStart {
		outcome.started = true
		outcome.reason = nil
		return
	}
	if !outcome.started {
		return
	}
	if event.Type == session.EventAssistantMessage {
		var data session.AssistantMessageData
		if event.DecodeData(&data) == nil {
			if joined := llm.ExtractTextContent(data.Message.Content); joined != "" {
				outcome.text = joined
			}
		}
	}
	if event.Type == session.EventTurnEnd {
		var data session.TurnEndData
		if event.DecodeData(&data) == nil {
			reason := data.Reason
			outcome.reason = &reason
		}
	}
}

// streamReasoning projects provider-reported reasoning to stderr as it streams,
// keeping final outcome derivation on committed Session events.
func streamReasoning(ctx cordis.Context, agent coreagent.Agent, stderr io.Writer) (func(), error) {
	open := false
	endsWithNewline := true
	closeLine := func() {
		if !open {
			return
		}
		if !endsWithNewline {
			_, _ = io.WriteString(stderr, "\n")
		}
		open = false
		endsWithNewline = true
	}
	disposer, err := coreagent.OnAssistantStream(ctx, func(payload coreagent.AssistantStreamPayload) error {
		if payload.Agent != agent {
			return nil
		}
		frame := payload.Frame
		if frame.Type == "start" || frame.Type == "end" {
			closeLine()
			return nil
		}
		chunk := frame.Chunk
		switch chunk.Type {
		case "reasoning-delta":
			if chunk.Text == "" {
				return nil
			}
			if !open {
				_, _ = io.WriteString(stderr, "dsh: reasoning:\n")
				open = true
			}
			_, _ = io.WriteString(stderr, chunk.Text)
			endsWithNewline = len(chunk.Text) > 0 && chunk.Text[len(chunk.Text)-1] == '\n'
		case "block-start":
			if chunk.BlockType != llm.BlockReasoning {
				closeLine()
			}
		case "block-end":
			if chunk.Block == nil || chunk.Block.Type != llm.BlockReasoning {
				closeLine()
			}
		case "usage":
		case "text-delta", "tool-call-delta", "finish":
			closeLine()
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return func() {
		disposer.Dispose()
		closeLine()
	}, nil
}

// adoptableHeader are the Session facts that decide whether the runner may drive
// it directly.
type adoptableHeader struct {
	cwd    string
	origin session.SessionOrigin
}

// assertAdoptable rejects a Session the one-shot runner must not adopt.
func assertAdoptable(header adoptableHeader, preset string, sessionID session.SessionID, cwd string) error {
	if preset != "" {
		// This bundle composes no preset roster, so resuming the session here
		// would silently run it under the headless tools and prompts instead of
		// the composition its log records.
		return fmt.Errorf(
			"session %q runs under agent preset %q, which the one-shot runner does not compose", sessionID, preset)
	}
	if header.origin == session.OriginSubagent {
		return fmt.Errorf("session %q is a subagent session and cannot be driven directly", sessionID)
	}
	if header.cwd == "" {
		return fmt.Errorf("session %q recorded no working directory, so it cannot be adopted", sessionID)
	}
	if header.cwd != cwd {
		return fmt.Errorf("session %q was recorded in %q, not %q", sessionID, header.cwd, cwd)
	}
	return nil
}

// presetForSession reads the preset the Session currently runs under, when the
// agent-preset registry is mounted.
func presetForSession(ctx cordis.Context, sess *session.Session) string {
	registry, ok := cordis.Get(ctx, agentpresetregistry.Key)
	if !ok || registry == nil {
		return ""
	}
	preset := registry.PresetForSession(sess)
	if preset == nil {
		return ""
	}
	return *preset
}

// resolveAgent adopts the persisted Session with the requested id.
func resolveAgent(
	ctx cordis.Context,
	registry *coreagent.AgentRegistry,
	sessionID session.SessionID,
	agentOptions *coreagent.AgentOptions,
	setup coreagent.AgentSetup,
	cwd string,
) (coreagent.Agent, error) {
	// Resuming promises the caller a log a later process can continue.
	if _, ok := cordis.Get(ctx, sessionpersistence.Key); !ok {
		return nil, errors.New(
			"headless --session-id requires the sessionPersistence service; the Session would not survive this process")
	}
	// The registry whose projection records the preset a Session currently runs
	// under: the header names only the creation-time preset, which a blank
	// Session can replace, so adoption cannot judge it without the projection.
	if _, ok := cordis.Get(ctx, agentpresetregistry.Key); !ok {
		return nil, errors.New(
			"headless --session-id requires the agentPresets service; the dsh-headless bundle mounts it")
	}
	if live, ok := registry.Get(sessionID); ok && live != nil {
		// A live Agent already has an owner that may still drive it.
		if err := assertAdoptable(adoptableHeader{
			cwd: live.Session().Header().Cwd, origin: live.Session().Header().Origin,
		}, presetForSession(ctx, live.Session()), sessionID, cwd); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf(
			"session %q is live in this process, so the one-shot runner cannot own an exclusive run interval", sessionID)
	}
	// The identity must already exist: a typo must not pass as a brand-new
	// conversation.
	persistence, _ := cordis.Get(ctx, sessionpersistence.Key)
	snapshot, statErr := persistence.Stat(context.Background(), sessionID)
	if statErr != nil {
		// A corrupt or unreadable log is a failure, not a missing identity: the
		// storage error is the diagnostic (DSH's non-missing SessionQueryError).
		return nil, statErr
	}
	if snapshot == nil {
		return nil, fmt.Errorf("session %q does not exist; omit --session-id to start a new Session", sessionID)
	}
	if err := assertAdoptable(adoptableHeader{
		cwd: snapshot.Header.Cwd, origin: snapshot.Header.Origin,
	}, presetForSessionHeader(ctx, *snapshot), sessionID, cwd); err != nil {
		return nil, err
	}
	handle, err := registry.Resume(ctx, coreagent.ResumeAgentOptions{
		ResumeSessionID: sessionID, AgentOptions: agentOptions, Setup: setup,
	})
	if err != nil {
		return nil, err
	}
	agent := handle.Agent
	// The observation was a snapshot: re-check the Session resume actually
	// attached, now that no other process can append.
	if err := assertAdoptable(adoptableHeader{
		cwd: agent.Session().Header().Cwd, origin: agent.Session().Header().Origin,
	}, presetForSession(ctx, agent.Session()), sessionID, cwd); err != nil {
		if handle.Dispose != nil {
			_ = handle.Dispose()
		}
		return nil, err
	}
	return agent, nil
}

// presetForSessionHeader reads the recorded preset from a persistence snapshot.
func presetForSessionHeader(ctx cordis.Context, snapshot sessionpersistence.SessionPersistenceSnapshot) string {
	if _, ok := cordis.Get(ctx, agentpresetregistry.Key); !ok {
		return ""
	}
	return snapshot.Header.AgentPreset
}

// fail reports an unexpected direct-driver failure and requests a failing exit.
func fail(streams IO, err error, jsonMode bool) {
	message := err.Error()
	if jsonMode {
		_, _ = io.WriteString(streams.Stdout, BoundJSONLine(map[string]any{
			"type": "error", "message": message,
		}, 0, 0)+"\n")
	}
	_, _ = fmt.Fprintf(streams.Stderr, "dsh: %s\n", message)
	streams.Exit(1)
}

// runOnce runs one task through one Agent and requests process exit.
func runOnce(ctx cordis.Context, config Config, streams IO) error {
	agents, hasAgents := cordis.Get(ctx, coreagent.Key)
	defaultModel, hasDefaultModel := cordis.Get(ctx, agentdefaultmodel.Key)
	sessions, hasSessions := cordis.Get(ctx, session.Key)
	// Early process shutdown can dispose the tree while settlement is pending.
	if !hasAgents || !hasDefaultModel || !hasSessions || agents == nil || defaultModel == nil || sessions == nil {
		return nil
	}
	// A Cordis overlay sets the row directly and bypasses the CLI trim check, so
	// the same public setting must fail here rather than become a blank identity.
	if config.SessionID != "" && trimSpace(config.SessionID) == "" {
		return errors.New("headless-runner: sessionId must not be blank")
	}

	startup, _ := cordis.Get(ctx, StartupKey)
	permissionMode := config.PermissionMode
	approvalPolicy := config.ApprovalPolicy
	var requestedRoots []string
	if startup != nil {
		if startup.PermissionMode != "" {
			permissionMode = startup.PermissionMode
		}
		if startup.ApprovalPolicy != "" {
			approvalPolicy = startup.ApprovalPolicy
		}
		requestedRoots = startup.AdditionalWritableRoots
	}
	permissions, hasPermissions := cordis.Get(ctx, permissionpresets.Key)
	if permissionMode != "" {
		if !hasPermissions || permissions == nil {
			return errors.New("headless --permission-mode requires the permissionPresets service")
		}
		if _, err := permissions.Resolve(permissionMode); err != nil {
			return err
		}
	}
	if approvalPolicy != "" {
		if _, ok := cordis.Get(ctx, userapproval.Key); !ok {
			return errors.New("headless --approval-policy requires the approval service")
		}
	}
	if len(requestedRoots) > 0 {
		// The patch grants --add-dir rights through the sandbox-policy row; a
		// composition that omits the grant must fail loud (checked against the
		// resolved policy once the Agent's session exists, see below).
		if _, ok := cordis.Get(ctx, sandboxpolicy.Key); !ok {
			return errors.New("headless --add-dir requires the sandbox-policy row to include headlessStartup.additionalWritableRoots; check the profile overlays")
		}
	}

	task := config.Task
	if startup != nil && startup.Task != "" {
		task = startup.Task
	}
	if task == "" || task == "-" {
		if streams.ReadIn == nil {
			return errors.New("a task is required, for example: dsh --profile headless \"run the tests\"")
		}
		read, err := streams.ReadIn()
		if err != nil {
			return err
		}
		task = read
	}
	if trimSpace(task) == "" {
		return errors.New("a task is required, for example: dsh --profile headless \"run the tests\"")
	}

	selection := defaultModel.CurrentSelection()
	agentOptions := &coreagent.AgentOptions{
		Provider: selection.Provider, Model: selection.Model, ReasoningEffort: selection.ReasoningEffort,
	}
	// A resumed Session continues with this run's configured model.
	setup := func(agentCtx cordis.Context, agent coreagent.Agent) (coreagent.AgentSetupCommit, error) {
		if config.SessionID != "" {
			previous := agent.Model().Current()
			configured := selection
			if configured.ReasoningEffort == "" && previous != nil &&
				previous.Provider == configured.Provider && previous.Model == configured.Model &&
				previous.ReasoningEffort != "" {
				configured.ReasoningEffort = previous.ReasoningEffort
			}
			if err := agent.Model().Select(configured); err != nil {
				return nil, err
			}
		}
		if _, err := coreagent.InstallModelSelection(agentCtx); err != nil {
			return nil, err
		}
		return nil, nil
	}
	sessionID := session.SessionID(config.SessionID)
	if sessionID == "" {
		sessionID = session.SessionID("session-" + newUUID())
	}
	cwd := processCwd()
	if filesystem, ok := cordis.Get(ctx, fs.Key); ok && filesystem != nil {
		if target, err := filesystem.Resolve(context.Background(), ".", fs.ResolveOptions{}); err == nil {
			cwd = filesystem.ProcessPath(target)
		}
	}
	var agent coreagent.Agent
	if config.SessionID == "" {
		handle, err := agents.Create(ctx, coreagent.CreateAgentOptions{
			SessionID: sessionID, Meta: &coreagent.CreateAgentMeta{Cwd: cwd},
			AgentOptions: agentOptions, Setup: setup,
		})
		if err != nil {
			return err
		}
		agent = handle.Agent
	} else {
		adopted, err := resolveAgent(ctx, agents, sessionID, agentOptions, setup, cwd)
		if err != nil {
			return err
		}
		agent = adopted
	}
	if len(requestedRoots) > 0 {
		policy, _ := cordis.Get(ctx, sandboxpolicy.Key)
		resolved, err := policy.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: agent.Session()})
		if err != nil {
			return err
		}
		granted := map[string]bool{}
		for _, root := range resolved.AdditionalWritableRoots {
			granted[root] = true
		}
		for _, root := range requestedRoots {
			if !granted[root] {
				return errors.New("headless --add-dir requires the sandbox-policy row to include headlessStartup.additionalWritableRoots; check the profile overlays")
			}
		}
	}
	if err := agent.WhenIdle(context.Background()); err != nil {
		return err
	}
	if config.SessionID != "" {
		// The resume-time check read a snapshot; an overlay can still append a
		// preset selection between it and the interval this run now owns, so
		// re-read the Session the runner holds before submitting the task.
		if err := assertAdoptable(adoptableHeader{
			cwd: agent.Session().Header().Cwd, origin: agent.Session().Header().Origin,
		}, presetForSession(ctx, agent.Session()), sessionID, cwd); err != nil {
			return err
		}
	}
	if permissionMode != "" && hasPermissions && permissions != nil {
		if err := permissions.Set(agent.Session(), permissionMode); err != nil {
			return err
		}
	}
	if approvalPolicy != "" {
		approval, _ := cordis.Get(ctx, userapproval.Key)
		current, hasCurrent := userapproval.ApprovalPolicy(""), false
		if approval != nil {
			current, hasCurrent = approval.OverrideOf(agent.Session())
		}
		// An equal explicit override is a no-op: re-applying it would append a
		// duplicate policy event DSH does not record.
		if !hasCurrent || current != approvalPolicy {
			if err := userapproval.SetApprovalPolicy(agent.Session(), approvalPolicy); err != nil {
				return err
			}
		}
	}
	firstSeq := session.SessionLogOffset(agent.Session().Seq())
	outcome := &runOutcome{}
	var projection *JSONProjection
	if config.JSON {
		created, err := ProjectJSONRun(ctx, agent, writeSink{writer: streams.Stdout}, JSONProjectionOptions{Cwd: cwd})
		if err != nil {
			return err
		}
		projection = created
	}
	stopReasoning := func() {}
	if projection == nil {
		stop, err := streamReasoning(ctx, agent, streams.Stderr)
		if err != nil {
			return err
		}
		stopReasoning = stop
	}
	var failure *struct {
		err      error
		atOffset session.SessionLogOffset
	}
	stopErrors, err := coreagent.OnError(ctx, func(payload coreagent.ErrorPayload) error {
		if payload.Agent == agent && payload.Error != nil {
			failure = &struct {
				err      error
				atOffset session.SessionLogOffset
			}{payload.Error, agent.Session().Seq()}
		}
		return nil
	})
	if err != nil {
		return err
	}
	stopTerminals, err := session.OnEvent(ctx, func(current *session.Session, event session.SessionEvent) {
		if current == agent.Session() && event.Type == session.EventTurnEnd &&
			failure != nil && session.SessionLogOffset(event.Seq) >= failure.atOffset {
			failure = nil
		}
	})
	if err != nil {
		return err
	}
	var foldFailure error
	stopOutcome, err := session.OnEvent(agent.Ctx(), func(current *session.Session, event session.SessionEvent) {
		if current != agent.Session() || foldFailure != nil {
			return
		}
		summarize(outcome, firstSeq, event)
	})
	if err != nil {
		return err
	}
	defer func() {
		stopErrors.Dispose()
		stopTerminals.Dispose()
		stopOutcome.Dispose()
		if projection != nil {
			projection.Dispose()
		}
	}()
	func() {
		defer stopReasoning()
		message := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(task)},
			llm.MessageSource{Kind: llm.SourceUser})
		if err := agent.Followup(message); err != nil {
			foldFailure = err
			return
		}
		for {
			if err := agent.WhenIdle(context.Background()); err != nil {
				foldFailure = err
				return
			}
			idleSeq := agent.Session().Seq()
			children, _ := waitForTreeWork(ctx, agent)
			if !children && agent.Status() == coreagent.StatusIdle && agent.Session().Seq() == idleSeq {
				break
			}
		}
	}()
	if _, err := sessions.Flush(context.Background(), agent.Session()); err != nil {
		return err
	}
	if failure != nil {
		return failure.err
	}
	if foldFailure != nil {
		return foldFailure
	}
	if projection == nil {
		_, _ = io.WriteString(streams.Stdout, outcome.text+"\n")
	} else {
		projection.Finish(outcome.text, outcome.reason)
	}
	if outcome.reason != nil && outcome.reason.Kind == "error" {
		detail := "turn failed"
		if outcome.reason.Error != nil {
			detail = outcome.reason.Error.Code + ": " + outcome.reason.Error.Message
		}
		_, _ = fmt.Fprintf(streams.Stderr, "dsh: %s\n", detail)
	}
	code := 1
	if outcome.reason != nil && outcome.reason.Kind == "completed" {
		code = 0
	}
	streams.Exit(code)
	return nil
}

// treeWorkWait is the Go-only observation joint standing in for DSH's
// replaceable `ctx.subagents` (the Go key is the concrete *subagent.Runtime, so
// a spec cannot substitute the service as DSH's `ctx.provide('subagents', …)`
// does). Production leaves it nil; a test scripts the child-work observations
// to pin the loop's idle/sequence re-check.
var treeWorkWait func(ctx cordis.Context, agent coreagent.Agent) (bool, error)

// waitForTreeWork reports whether the Agent's tree still has work.
func waitForTreeWork(ctx cordis.Context, agent coreagent.Agent) (bool, error) {
	if treeWorkWait != nil {
		return treeWorkWait(ctx, agent)
	}
	subagents, _ := cordis.Get(ctx, subagent.Key)
	if subagents == nil {
		return false, nil
	}
	return subagents.WaitForTreeWork(agent)
}

// writeSink adapts an io.Writer to the JSON sink.
type writeSink struct{ writer io.Writer }

// Write implements JsonSink.
func (s writeSink) Write(chunk string) (int, error) { return io.WriteString(s.writer, chunk) }

// newUUID mints DSH's randomUUID-equivalent identity.
func newUUID() string {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		panic(err)
	}
	buffer[6] = (buffer[6] & 0x0f) | 0x40
	buffer[8] = (buffer[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(buffer)
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32]
}

// processCwd is the process working directory.
func processCwd() string {
	cwd, err := filepath.Abs(".")
	if err != nil {
		return "."
	}
	return cwd
}

// trimSpace trims whitespace around a value.
func trimSpace(value string) string { return strings.TrimSpace(value) }

var _ = json.Marshal
