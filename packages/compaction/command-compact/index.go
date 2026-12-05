// Port of DSH packages/compaction/command-compact/src/index.ts.
//
// Human-facing `/compact` command over the backend-independent compaction
// seam.

package commandcompact

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/compaction/compaction"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// Name is DSH `export const name`.
const Name = "command-compact"

const usage = "Usage: /compact (no arguments)"

// expectedFailure converts expected capability failures into concise
// human-only outcomes.
func expectedFailure(err *compaction.ManualCompactionError) commands.CommandResult {
	switch err.Code {
	case compaction.ErrBusy:
		return commands.Failure("Compaction is unavailable because this process has an active compaction, or the agent is not idle.")
	case compaction.ErrCancelled:
		return commands.Failure("Compaction cancelled.")
	case compaction.ErrChanged:
		return commands.Failure("The history selected for compaction changed before it could be replaced. The attempt is recorded in the session log.")
	case compaction.ErrSummary:
		return commands.Failure("Compaction could not produce a useful summary. The attempt is recorded in the session log.")
	case compaction.ErrCommit:
		return commands.Failure("Compaction did not finish cleanly; some session history may have changed. Inspect the current session state before retrying.")
	case compaction.ErrPersistence:
		return commands.Failure("Compaction finished, but the session could not be saved.")
	default:
		// DSH assertNever: a closed union gained an unhandled member.
		panic(fmt.Sprintf("unknown manual compaction error code: %s", err.Code))
	}
}

// ManualCompactAgent is the compaction capability of a live Agent: its
// session, route options (read at call time) and idle maintenance gate.
func ManualCompactAgent(agent coreagent.Agent) compaction.ManualCompactAgentContext {
	options := compaction.CompactionAgentOptions{}
	if live := agent.Options(); live != nil {
		options.Provider, options.Model = live.Provider, live.Model
	}
	return compaction.ManualCompactAgentContext{
		CompactionAgentContext: compaction.CompactionAgentContext{Session: agent.Session(), Options: options},
		RunMaintenance:         agent.RunMaintenance,
	}
}

// executeCompact executes one argument-free manual compaction request.
func executeCompact(ctx cordis.Context, invocation commands.CommandInvocation) (commands.CommandResult, error) {
	if len(strings.TrimSpace(invocation.RawInput)) > 0 {
		return commands.Failure(usage), nil
	}
	engine, ok := ctx.Get(compaction.Key)
	if !ok || engine == nil {
		return commands.CommandResult{}, errors.New("command-compact: compaction service is unavailable")
	}
	result, err := engine.CompactNow(ManualCompactAgent(invocation.Agent), invocation.Signal, invocation.CommandID)
	if err != nil {
		if invocation.Signal != nil && invocation.Signal.Err() != nil {
			return commands.Failure("Compaction cancelled."), nil
		}
		if manual, ok := compaction.AsManualCompactionError(err); ok {
			return expectedFailure(manual), nil
		}
		return commands.CommandResult{}, err
	}
	if result == nil {
		return commands.Success("No compactable history yet."), nil
	}
	success := commands.Success(fmt.Sprintf("Compacted %d history items (~%s tokens).", len(result.ShadowedSeqs), sf.FormatNumber(result.ShadowedTokenCount)))
	seq := result.SummarySeq
	success.SourceEventSeq = &seq
	return success, nil
}

// Plugin is the `@deepseek-ai/dsh-command-compact` Loader row (DSH `apply`):
// it registers `/compact` for every composed human-command adapter.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is DSH `export const inject = ['commands', 'compaction']`.
func (*Plugin) Inject() []string { return []string{commands.ServiceName, compaction.ServiceName} }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	var (
		mu      sync.Mutex
		closing bool
		active  sync.WaitGroup
	)
	// Drain before registration: teardown is LIFO, so no new invocation can
	// enter while already-started handlers quiesce.
	if _, err := ctx.EffectLabeled("command-compact lifecycle", func() cordis.Effect {
		return cordis.Effect{func() {
			mu.Lock()
			closing = true
			mu.Unlock()
			active.Wait()
		}}
	}); err != nil {
		return err
	}
	runtime, _ := ctx.Get(commands.Key)
	_, err := runtime.Register(ctx, commands.CommandDefinition{
		DefinitionID: commands.CommandDefinitionId(PackageName),
		Name:         "compact",
		Description:  "Compact older conversation history",
		Handler: func(invocation commands.CommandInvocation) (commands.CommandResult, error) {
			mu.Lock()
			tracked := !closing
			if tracked {
				active.Add(1)
			}
			mu.Unlock()
			if tracked {
				defer active.Done()
			}
			return executeCompact(ctx, invocation)
		},
	})
	return err
}
