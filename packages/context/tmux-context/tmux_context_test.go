// Port of DSH packages/context/tmux-context/tests/tmux-context.spec.ts over a
// scripted `shell` executor (the activation-race cases need the agent loop
// and kernel prepend; see PARITY.md).

package tmuxcontext

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
)

const defaultLayout = "d517,270x71,0,0{135x71,0,0,87,134x71,136,0[134x35,136,0,90,134x35,136,36,93]}"

func tmuxLine(edit func([]string)) string {
	fields := []string{"0", "1", "node", "2", "%90", "1", "0", defaultLayout}
	if edit != nil {
		edit(fields)
	}
	return strings.Join(fields, `\t`)
}

func runResult(stdout string, exitCode int) shell.ShellRunResult {
	return shell.ShellRunResult{ExitCode: &exitCode, TimeoutMs: 60_000, Stdout: shell.CollectedOutput{Text: stdout}}
}

// fakeShell is a scriptable `shell` recording the commands it ran.
type fakeShell struct {
	mu           sync.Mutex
	commands     []string
	result       shell.ShellRunResult
	runError     error
	resolveError error
}

func (*fakeShell) SandboxMode() sandbox.SandboxMode { return "" }

func (f *fakeShell) Resolve(request shell.ShellExecRequest) (shell.ShellExecSpec, error) {
	if f.resolveError != nil {
		return shell.ShellExecSpec{}, f.resolveError
	}
	return shell.ShellExecSpec{Command: request.Command, Workdir: "/work", TimeoutMs: 60_000, Signal: request.Signal}, nil
}

func (f *fakeShell) Execute(spec shell.ShellExecSpec) (shell.ShellExecution, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commands = append(f.commands, spec.Command)
	return execution{shell: f}, nil
}

// execution implements only Result; the embedded process is never used.
type execution struct {
	shell.ShellProcess
	shell *fakeShell
}

func (e execution) Result() (shell.ShellRunResult, error) {
	if e.shell.runError != nil {
		return shell.ShellRunResult{}, e.shell.runError
	}
	return e.shell.result, nil
}

type bench struct {
	t      *testing.T
	root   cordis.Context
	agents *coreagent.AgentRegistry
	shell  *fakeShell
}

func mountWith(t *testing.T, config map[string]any, withShell bool) (*bench, error) {
	t.Helper()
	b := &bench{t: t, root: cordis.Root()}
	t.Cleanup(func() { _ = b.root.DisposeAll() })
	if _, err := b.root.Plugin(sessionprojection.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	agents, err := agenttest.Mount(b.root)
	if err != nil {
		t.Fatal(err)
	}
	b.agents = agents
	if withShell {
		b.shell = &fakeShell{result: runResult(tmuxLine(nil)+"\n", 0)}
		if _, err := b.root.Provide(shell.Key, shell.ShellExecutor(b.shell)); err != nil {
			t.Fatal(err)
		}
	}
	var value cordis.Value
	if config != nil {
		value = config
	}
	fiber, err := b.root.Plugin(&Plugin{}, value)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	return b, err
}

func mount(t *testing.T, config map[string]any, withShell bool) *bench {
	t.Helper()
	b, err := mountWith(t, config, withShell)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *bench) agent(id string) *agenttest.Stub {
	agent := agenttest.New(b.root, id, "")
	dispose, err := b.agents.Register(b.root, agent)
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(dispose)
	return agent
}

func appendEvent(t *testing.T, s *session.Session, eventType string, data any) {
	t.Helper()
	var surface *session.SurfaceIntent
	if eventType == session.EventUserMessage {
		surface = &session.SurfaceIntent{SurfaceOp: session.AppendOp}
	}
	if _, err := s.Append(eventType, data, surface); err != nil {
		t.Fatal(err)
	}
}

func openMessageTurn(t *testing.T, s *session.Session, turn int) {
	t.Helper()
	appendEvent(t, s, session.EventTurnStart, session.TurnStartData{Turn: turn})
	appendEvent(t, s, session.EventUserMessage, llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock("turn " + strconv.Itoa(turn))}, llm.MessageSource{Kind: llm.SourceUser}))
}

func endTurn(t *testing.T, s *session.Session, turn int) {
	t.Helper()
	appendEvent(t, s, session.EventTurnEnd, map[string]any{"turn": turn, "reason": map[string]any{"kind": "completed"}})
}

func (b *bench) fire(c context.Context, agent *agenttest.Stub, turn, step int) {
	b.t.Helper()
	if c == nil {
		c = context.Background()
	}
	payload := coreagent.PreStepPayload{Messages: []llm.Message{}, Turn: turn, Step: step, ModelSelection: coreagent.ModelSelection{Provider: "mock", Model: "mock"}}
	decision, err := coreagent.Waterfall(coreagent.AgentEvents(b.root, agent, nil), c, coreagent.EventPreStep, payload,
		func(context.Context) (coreagent.PreStepDecision, error) {
			return coreagent.PreStepDecision{Kind: coreagent.DecisionEnter, Messages: []llm.Message{}}, nil
		})
	if err != nil {
		b.t.Fatal(err)
	}
	if decision.Kind == coreagent.DecisionEnter {
		for _, message := range decision.Messages {
			appendEvent(b.t, agent.Session(), session.EventUserMessage, message)
		}
	}
}

func contextEvents(t *testing.T, s *session.Session) ([]string, []session.SessionEvent) {
	t.Helper()
	texts, events := []string{}, []session.SessionEvent{}
	for _, event := range s.Events() {
		if event.Type != session.EventUserMessage {
			continue
		}
		message, err := session.DecodeData[llm.Message](event)
		if err != nil {
			t.Fatal(err)
		}
		if message.Source.Kind != Name {
			continue
		}
		text := ""
		for _, block := range message.Content {
			if block.Type == llm.BlockText {
				text = block.Text
				break
			}
		}
		texts = append(texts, text)
		events = append(events, event)
	}
	return texts, events
}

func contextTexts(t *testing.T, s *session.Session) []string {
	texts, _ := contextEvents(t, s)
	return texts
}

func (b *bench) commands() int {
	b.shell.mu.Lock()
	defer b.shell.mu.Unlock()
	return len(b.shell.commands)
}

func TestInjectsTheTmuxLocationOnTheFirstStepOfATurn(t *testing.T) {
	b := mount(t, nil, true)
	agent := b.agent("first")
	openMessageTurn(t, agent.Session(), 1)
	b.fire(nil, agent, 1, 1)

	want := "tmux location (turn 1):\nsession 0, window 1 \"node\", pane 2 %90\nwindow active=1, pane active=0, layout " + defaultLayout
	texts, events := contextEvents(t, agent.Session())
	if len(texts) != 1 || texts[0] != want {
		t.Fatalf("%q", texts)
	}
	message, _ := session.DecodeData[llm.Message](events[0])
	source, _ := json.Marshal(message.Source)
	wantSource := `{"kind":"tmux-context","form":"snapshot","sections":[{"name":"tmux-context","text":` + jsonString(want) + `}]}`
	if string(source) != wantSource {
		t.Fatalf("\n got %s\nwant %s", source, wantSource)
	}
	if events[0].SurfaceOp == nil || *events[0].SurfaceOp != session.AppendOp {
		t.Fatal("surface op")
	}
}

func TestQueriesThePaneThisProcessRunsInAndMatchesItsTty(t *testing.T) {
	b := mount(t, nil, true)
	agent := b.agent("command")
	openMessageTurn(t, agent.Session(), 1)
	b.fire(nil, agent, 1, 1)
	if b.commands() != 1 {
		t.Fatal(b.shell.commands)
	}
	command := b.shell.commands[0]
	for _, part := range []string{
		`[ -n "$TMUX_PANE" ]`,
		`tmux display-message -t "$TMUX_PANE" -p`,
		"ps -o tty= -p " + strconv.Itoa(os.Getpid()),
		"#{pane_tty}",
		`[ "$pane_tty" = "/dev/$self_tty" ]`,
		`'#{session_name}\t#{window_index}\t#{window_name}\t#{pane_index}\t#{pane_id}\t#{window_active}\t#{pane_active}\t#{window_layout}'`,
	} {
		if !strings.Contains(command, part) {
			t.Fatalf("missing %q in\n%s", part, command)
		}
	}
}

func TestDoesNotRunOnLaterSteps(t *testing.T) {
	b := mount(t, nil, true)
	agent := b.agent("later-step")
	openMessageTurn(t, agent.Session(), 1)
	b.fire(nil, agent, 1, 2)
	if b.commands() != 0 || len(contextTexts(t, agent.Session())) != 0 {
		t.Fatal("ran on a later step")
	}
}

func TestReinjectsANewTurnOnlyWhenTmuxStateChanged(t *testing.T) {
	b := mount(t, nil, true)
	agent := b.agent("change")
	s := agent.Session()
	openMessageTurn(t, s, 1)
	b.fire(nil, agent, 1, 1)
	endTurn(t, s, 1)
	openMessageTurn(t, s, 2)
	b.fire(nil, agent, 2, 1)
	endTurn(t, s, 2)
	if len(contextTexts(t, s)) != 1 {
		t.Fatal("unchanged state re-injected")
	}
	b.shell.result = runResult(tmuxLine(func(f []string) { f[2] = "shell"; f[4] = "%12" })+"\n", 0)
	openMessageTurn(t, s, 3)
	b.fire(nil, agent, 3, 1)
	texts := contextTexts(t, s)
	if len(texts) != 2 || !strings.Contains(texts[1], "tmux location (turn 3):") || !strings.Contains(texts[1], `window 1 "shell", pane 2 %12`) {
		t.Fatalf("%q", texts)
	}
}

func TestHonorsAPositiveRefreshInterval(t *testing.T) {
	b := mount(t, map[string]any{"refreshIntervalMs": 10_000}, true)
	agent := b.agent("interval")
	s := agent.Session()
	openMessageTurn(t, s, 1)
	b.fire(nil, agent, 1, 1)
	endTurn(t, s, 1)
	_, events := contextEvents(t, s)
	injected := events[0].Time
	previous := now
	t.Cleanup(func() { now = previous })

	b.shell.result = runResult(tmuxLine(func(f []string) { f[4] = "%99" })+"\n", 0)
	now = func() int64 { return injected + 4_000 }
	openMessageTurn(t, s, 2)
	b.fire(nil, agent, 2, 1)
	if len(contextTexts(t, s)) != 1 || b.commands() != 1 {
		t.Fatal("queried inside the interval")
	}
	now = func() int64 { return injected + 11_000 }
	openMessageTurn(t, s, 3)
	b.fire(nil, agent, 3, 1)
	if len(contextTexts(t, s)) != 2 || b.commands() != 2 {
		t.Fatal("not re-injected past the interval")
	}
}

func TestTreatsUnusablePriorReadingsAsAbsentOrEmpty(t *testing.T) {
	for _, block := range []llm.ContentBlock{
		{Type: llm.BlockReasoning, Text: "not a location"},
		llm.TextBlock("single line, no newline"),
	} {
		b := mount(t, nil, true)
		agent := b.agent("prior")
		s := agent.Session()
		openMessageTurn(t, s, 1)
		appendEvent(t, s, session.EventUserMessage, llm.CreateUserMessage([]llm.ContentBlock{block}, llm.MessageSource{Kind: Name, Raw: json.RawMessage(`{"kind":"tmux-context"}`)}))
		b.fire(nil, agent, 1, 1)
		texts := contextTexts(t, s)
		if b.commands() != 1 || !strings.Contains(texts[len(texts)-1], "tmux location (turn 1):") {
			t.Fatalf("%q", texts)
		}
	}
}

func TestNoOpPaths(t *testing.T) {
	t.Run("no shell", func(t *testing.T) {
		b := mount(t, nil, false)
		agent := b.agent("no-shell")
		openMessageTurn(t, agent.Session(), 1)
		b.fire(nil, agent, 1, 1)
		if len(contextTexts(t, agent.Session())) != 0 {
			t.Fatal("injected")
		}
	})
	for name, result := range map[string]shell.ShellRunResult{
		"nonzero exit":      runResult("", 1),
		"no exit code":      {Stdout: shell.CollectedOutput{Text: tmuxLine(nil)}},
		"wrong field count": runResult("0\\t1\\tnode\n", 0),
		"empty pane id":     runResult(tmuxLine(func(f []string) { f[4] = "" })+"\n", 0),
	} {
		t.Run(name, func(t *testing.T) {
			b := mount(t, nil, true)
			b.shell.result = result
			agent := b.agent("noop")
			openMessageTurn(t, agent.Session(), 1)
			b.fire(nil, agent, 1, 1)
			if b.commands() != 1 || len(contextTexts(t, agent.Session())) != 0 {
				t.Fatal("injected")
			}
		})
	}
}

func TestWarnsAndInjectsNothingWhenTheExecutorRejects(t *testing.T) {
	for name, edit := range map[string]func(*fakeShell){
		"run":     func(f *fakeShell) { f.runError = errors.New("spawn failed") },
		"resolve": func(f *fakeShell) { f.resolveError = errors.New("spawn failed") },
	} {
		t.Run(name, func(t *testing.T) {
			b := mount(t, nil, true)
			edit(b.shell)
			agent := b.agent("reject")
			openMessageTurn(t, agent.Session(), 1)
			b.fire(nil, agent, 1, 1)
			if len(contextTexts(t, agent.Session())) != 0 {
				t.Fatal("injected")
			}
			found := false
			for _, record := range b.root.Logger().Service().Records() {
				if strings.Contains(record.Message, "tmux location query failed: spawn failed; injecting no location this turn") {
					found = true
				}
			}
			if !found {
				t.Fatal("no warning")
			}
		})
	}
}

func TestSkipsAnAbortedSubmission(t *testing.T) {
	b := mount(t, nil, true)
	agent := b.agent("aborted")
	openMessageTurn(t, agent.Session(), 1)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	b.fire(cancelled, agent, 1, 1)
	if b.commands() != 0 || len(contextTexts(t, agent.Session())) != 0 {
		t.Fatal("ran for an aborted step")
	}
}

func TestRejectsInvalidRefreshIntervalsAtLoad(t *testing.T) {
	for _, value := range []float64{-1, 1.5} {
		_, err := mountWith(t, map[string]any{"refreshIntervalMs": value}, false)
		if err == nil || !strings.Contains(err.Error(), "tmux-context: refreshIntervalMs must be a non-negative safe integer") {
			t.Fatalf("%v: %v", value, err)
		}
	}
}

func TestReadingCheckpointSchema(t *testing.T) {
	if state, err := decodeReading(json.RawMessage(`null`)); err != nil || state != nil {
		t.Fatal(state, err)
	}
	if state, err := decodeReading(json.RawMessage(`{"state":"s","time":5}`)); err != nil || state.State != "s" || state.Time != 5 {
		t.Fatal(state, err)
	}
	if _, err := decodeReading(json.RawMessage(`{"state":"s"}`)); err == nil {
		t.Fatal("accepted a partial checkpoint")
	}
}
