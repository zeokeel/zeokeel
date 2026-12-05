// Port of DSH packages/experimental/forge-session/src/reference-lookup.ts.
//
// Resolve unqualified CLI references in the shell execution world and persist
// only confirmed URLs. DSH observes `tools/result` (only while the tools and
// shell services exist) and runs each lookup in the same shell service, cwd,
// managed environment, and standing sandbox policy as the call that named it.

package forgesession

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	llmpkg "github.com/zeokeel/zeokeel/packages/llm/llm"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	"github.com/zeokeel/zeokeel/packages/shell/shell"
	shellenv "github.com/zeokeel/zeokeel/packages/shell/shell-env"
)

// DiscoveryTimeoutCode is the deadline code of one reference lookup.
const DiscoveryTimeoutCode = "FORGE_DISCOVERY_TIMEOUT"

// completedShell is the canonical foreground result of a completed call.
type completedShell struct {
	Kind     string  `json:"kind"`
	Cwd      string  `json:"cwd"`
	ExitCode *int    `json:"exitCode"`
	Signal   *string `json:"signal"`
	TimedOut bool    `json:"timedOut"`
	Aborted  bool    `json:"aborted"`
}

// shellArguments is the `{command}` argument shape of a shell call.
type shellArguments struct {
	Command *string `json:"command"`
}

// lookup is one read-only lookup for a completed call that named a reference.
type lookup struct {
	// exec is the call whose shell execution world the lookup reuses.
	exec *tools.ToolExecution
	// session is the Session the call belongs to.
	session *session.Session
	command string
	cwd     string
	// rules is the rule set the call was read with.
	rules CommandRules
	// rule is the id of the rule whose lookup runs.
	rule string
}

// observeReferences observes completed foreground Bash calls while the tools,
// shell, and shell-env services exist.
func observeReferences(ctx cordis.Context, timeoutMs int64, rules func() CommandRules, record func(*session.Session, string)) {
	_, _ = ctx.Inject([]string{tools.ServiceName, shell.ServiceName, shellenv.ServiceName}, func(scope cordis.Context) error {
		executor, err := scope.Require(shell.Key)
		if err != nil {
			return err
		}
		environment, err := scope.Require(shellenv.Key)
		if err != nil {
			return err
		}
		lifetime, cancel := context.WithCancelCause(context.Background())
		work := &tasks{}
		var mu sync.Mutex
		// queued are the lookups of settled program calls, keyed by the token
		// of the call that encloses them.
		queued := map[tools.ToolExecutionToken][]lookup{}
		if _, err := scope.Effect(func() cordis.Effect {
			return cordis.Effect{func() {
				cancel(fmt.Errorf("forge-session: reference lookups stopped"))
				work.closeAndWait()
			}}
		}); err != nil {
			return err
		}

		_, err = tools.OnResult(scope, func(exec *tools.ToolExecution, result tools.ToolExecutionResult) error {
			mu.Lock()
			pending := append([]lookup{}, queued[exec.Token]...)
			delete(queued, exec.Token)
			pending = append(pending, prepare(scope, exec, result, rules)...)
			if len(pending) == 0 {
				mu.Unlock()
				return nil
			}
			if exec.Parent != nil {
				queued[exec.Parent] = append(queued[exec.Parent], pending...)
				mu.Unlock()
				return nil
			}
			mu.Unlock()
			if !work.add() {
				return nil
			}
			go func() {
				defer work.done()
				runLookups(scope, executor, environment, pending, lifetime, timeoutMs, record)
			}()
			return nil
		})
		return err
	})
}

// prepare lists the lookups one settled call needs, in command order.
func prepare(scope cordis.Context, exec *tools.ToolExecution, result tools.ToolExecutionResult, rules func() CommandRules) []lookup {
	if exec.Name != "bash" || exec.Agent == nil || result.IsError {
		return nil
	}
	var arguments shellArguments
	if len(exec.Arguments) == 0 || json.Unmarshal(exec.Arguments, &arguments) != nil || arguments.Command == nil {
		return nil
	}
	var shellValue completedShell
	if len(result.Value) == 0 || json.Unmarshal(result.Value, &shellValue) != nil {
		return nil
	}
	if shellValue.Kind != "foreground" || shellValue.Cwd == "" || shellValue.ExitCode == nil || *shellValue.ExitCode != 0 ||
		shellValue.Signal != nil || shellValue.TimedOut || shellValue.Aborted {
		return nil
	}
	printed := llmpkg.ExtractTextContent(result.Content, llmpkg.ExtractTextOptions{Separator: "\n"})
	current := rules()
	command := *arguments.Command
	evidence := current.Evidence(command)
	if evidence == nil || len(current.Printed(printed, *evidence)) > 0 {
		return nil
	}
	target := exec.Agent.Session()
	lookups := []lookup{}
	for _, named := range current.Named(command) {
		if named.Lookup == nil {
			continue
		}
		lookups = append(lookups, lookup{
			exec: exec, session: target, command: *named.Lookup, cwd: shellValue.Cwd, rules: current, rule: named.Rule,
		})
	}
	return lookups
}

// runLookups runs lookups in call order; a failed lookup is logged and does not
// stop the next one.
func runLookups(scope cordis.Context, executor shell.ShellExecutor, environment *shellenv.ShellEnvRegistry,
	lookups []lookup, lifetime context.Context, timeoutMs int64, record func(*session.Session, string)) {
	signal, cancel := fuseContexts(lifetime)
	defer cancel(nil)
	for _, entry := range lookups {
		if err := resolveLookup(scope, executor, environment, entry, signal, timeoutMs, record); err != nil {
			if context.Cause(signal) != nil {
				return
			}
			scope.Logger().Warn(fmt.Sprintf("forge-session: change request reference lookup failed; use a full change request URL to bind it: %v", err), nil)
		}
	}
}

// resolveLookup runs one lookup and records the URL it confirms.
func resolveLookup(scope cordis.Context, executor shell.ShellExecutor, environment *shellenv.ShellEnvRegistry,
	entry lookup, signal context.Context, timeoutMs int64, record func(*session.Session, string)) error {
	if err := context.Cause(signal); err != nil {
		return err
	}
	workdir := entry.cwd
	limit := float64(timeoutMs)
	request := shell.ShellExecRequest{
		Command:   entry.command,
		Workdir:   &workdir,
		TimeoutMs: &limit,
		Signal:    signal,
	}
	if env, err := environment.Collect(entry.exec); err == nil {
		request.DshEnv = env
	}
	if policies, ok := scope.Get(sandboxpolicy.Key); ok && policies != nil {
		if policy, err := policies.Resolve(sandboxpolicy.SandboxPolicyRequest{Session: entry.session}); err == nil {
			request.SandboxPolicy = &policy
		}
	}
	spec, err := executor.Resolve(request)
	if err != nil {
		return err
	}
	execution, err := executor.Execute(spec)
	if err != nil {
		return err
	}
	output, err := execution.Result()
	if err != nil {
		return err
	}
	if err := context.Cause(signal); err != nil {
		return err
	}
	if output.ExitCode == nil || *output.ExitCode != 0 || output.Signal != "" || output.TimedOut || output.Aborted || output.Stdout.Truncated {
		return fmt.Errorf("the %s lookup did not complete successfully", entry.rule)
	}
	url := entry.rules.LookupURL(output.Stdout.Text, entry.rule)
	if url == nil {
		return fmt.Errorf("the %s lookup printed no change request URL", entry.rule)
	}
	record(entry.session, *url)
	return nil
}

// fuseContexts is `AbortSignal.any`: cancellation follows the first source that
// fires, with its cause.
func fuseContexts(sources ...context.Context) (context.Context, func(error)) {
	joined, cancel := context.WithCancelCause(context.WithoutCancel(context.Background()))
	stops := make([]func() bool, 0, len(sources))
	for _, source := range sources {
		if source == nil {
			continue
		}
		if cause := context.Cause(source); cause != nil {
			cancel(cause)
			return joined, func(error) {}
		}
		stops = append(stops, context.AfterFunc(source, func() { cancel(context.Cause(source)) }))
	}
	return joined, func(cause error) {
		cancel(cause)
		for _, stop := range stops {
			stop()
		}
	}
}

// tasks is a wait group that refuses new work once closed.
type tasks struct {
	mu     sync.Mutex
	wg     sync.WaitGroup
	closed bool
}

func (t *tasks) add() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return false
	}
	t.wg.Add(1)
	return true
}

func (t *tasks) done() { t.wg.Done() }

func (t *tasks) closeAndWait() {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	t.wg.Wait()
}
