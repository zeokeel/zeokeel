// Port of DSH packages/core/tools/src/batch.ts.
//
// Schedules one assistant step's tool calls. Exclusive calls form barriers;
// parallel calls use a bounded rolling pool and are reclassified before
// start. Dispatch may overlap (goroutines), while policy, results, and
// result context remain model-ordered. Abort or an internal scheduler
// failure stops replenishment and drains started calls.
//
// Abort records synthetic error results for skipped calls so replay stays
// valid. A terminal scheduler failure returns after draining; the owning step
// records conservative recovery results before closing.

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// DefaultMaxParallelToolCalls is how many concurrency-safe calls of one
// batch run at once when the batch sets no MaxParallelToolCalls.
const DefaultMaxParallelToolCalls = 10

// plannedCall is one tool call after argument parsing, ready to schedule.
type plannedCall struct {
	block llm.ContentBlock
	input ToolExecutionInput
}

// slot is a settled dispatch awaiting model-order finalization.
type slot struct {
	dispatch ScheduledToolDispatch
	exec     *ToolExecution
}

// groupOutcome is one scheduler group outcome, including a drained
// cancellation.
type groupOutcome struct {
	consumed  int
	aborted   bool
	concluded bool
}

// ExecuteToolBatch executes raw calls with ordered policy and results around
// overlapping tool bodies. Abort drains started calls and synthesizes
// results for skipped calls. Internal failures drain before returning a
// *ToolBatchExecutionError with the already committed results and context.
func ExecuteToolBatch(input ToolBatchInput, pipeline *ToolExecutionPipeline) (ToolBatchResult, error) {
	if input.MaxParallelToolCalls < 0 {
		return ToolBatchResult{}, errors.New("maxParallelToolCalls must be a positive integer")
	}
	signal := input.Signal
	if signal == nil {
		signal = context.Background()
	}
	limit := input.MaxParallelToolCalls
	if limit == 0 {
		limit = DefaultMaxParallelToolCalls
	}
	settlement := &batchSettlement{input: input}
	planned := make([]plannedCall, len(input.Calls))
	for index, block := range input.Calls {
		planned[index] = plannedCall{block: block, input: ToolExecutionInput{
			CallID:    block.ID,
			Name:      block.Name,
			Arguments: parseArguments(block.Arguments),
			Agent:     input.Agent,
			ToolStep:  input.ToolStep,
			Signal:    signal,
		}}
	}
	next := 0
	concluded := false
	for next < len(planned) {
		// Commit before classifying again so registry changes affect unstarted calls.
		first := planned[next]
		modeValue, err := pipeline.stageExecutionMode(first.input)
		if err != nil {
			return ToolBatchResult{}, &ToolBatchExecutionError{Cause: err, Partial: settlement.result(nil)}
		}
		mode := modeValue.Kind
		group := planned[next : next+1]
		if mode == ModeParallel {
			group = planned[next:]
		}
		outcome, err := runGroup(pipeline, settlement, limit, group, mode, signal)
		if err != nil {
			return ToolBatchResult{}, &ToolBatchExecutionError{Cause: err, Partial: settlement.result(nil)}
		}
		next += outcome.consumed
		concluded = concluded || outcome.concluded
		if outcome.aborted {
			for _, call := range planned[next:] {
				if err := settlement.skip(call.block); err != nil {
					return ToolBatchResult{}, &ToolBatchExecutionError{Cause: err, Partial: settlement.result(nil)}
				}
			}
			return settlement.result(&concluded), nil
		}
	}
	return settlement.result(&concluded), nil
}

// parseArguments parses model arguments, preserving invalid JSON as text and
// mapping empty input to `{}`.
func parseArguments(raw string) json.RawMessage {
	if raw == "" {
		return json.RawMessage("{}")
	}
	if json.Valid([]byte(raw)) {
		return json.RawMessage(raw)
	}
	encoded, _ := marshalJSON(raw)
	return encoded
}

type settled struct {
	index    int
	dispatch ScheduledToolDispatch
	failure  error
}

// runGroup runs one exclusive barrier or parallel pool.
func runGroup(pipeline *ToolExecutionPipeline, settlement *batchSettlement, maxParallel int, group []plannedCall, mode string, signal context.Context) (groupOutcome, error) {
	slots := make([]*slot, len(group))
	callSeqs := make([]*session.SessionSeq, len(group))
	nextToStart, committed, started := 0, 0, 0
	aborted := signal.Err() != nil
	concluded := false
	// schedulerFailure is the first internal failure. A dispatch goroutine
	// records its failure as soon as it settles (DSH's awaited rejection), so a
	// prepare still in flight can observe it before it starts one more body.
	var failureMu sync.Mutex
	var schedulerFailure error
	inFlight := 0
	done := make(chan settled, len(group))
	executions := make([]*ToolExecution, len(group))

	commitReady := func() error {
		for committed < len(group) {
			ready := slots[committed]
			if ready == nil {
				break
			}
			result, err := pipeline.stageComplete(ready.exec, ready.dispatch)
			if err != nil {
				return err
			}
			if err := settlement.commit(group[committed].block, result, callSeqs[committed]); err != nil {
				return err
			}
			concluded = concluded || result.ConcludesTurn
			committed++
		}
		return nil
	}

	failed := func() error {
		failureMu.Lock()
		defer failureMu.Unlock()
		return schedulerFailure
	}
	noteFailure := func(err error) error {
		failureMu.Lock()
		defer failureMu.Unlock()
		if schedulerFailure == nil {
			schedulerFailure = err
		}
		return schedulerFailure
	}
	receive := func(item settled) {
		inFlight--
		if item.failure != nil {
			noteFailure(item.failure)
			return
		}
		slots[item.index] = &slot{dispatch: item.dispatch, exec: executions[item.index]}
	}

	startCall := func(index int) error {
		call := group[index]
		seq, err := settlement.start(call.block)
		if err != nil {
			return err
		}
		callSeqs[index] = seq
		started++
		prepared, prepareErr := pipeline.stagePrepare(call.input)
		if prepareErr != nil {
			return prepareErr
		}
		if err := failed(); err != nil {
			return err
		}
		switch prepared.Kind {
		case StageDispatch:
			executions[index] = prepared.Exec
			inFlight++
			go func() {
				var outcome ScheduledToolDispatch
				failure := contain(func() error {
					var err error
					outcome, err = pipeline.stageDispatch(prepared.Exec)
					return err
				})
				if failure != nil {
					noteFailure(failure)
				}
				done <- settled{index: index, dispatch: outcome, failure: failure}
			}()
		case StagePostResult, StageFinalResult:
			slots[index] = &slot{dispatch: ScheduledToolDispatch{Kind: prepared.Kind, Result: prepared.Result}, exec: prepared.Exec}
		default:
			return errors.New("unreachable variant in tool-call scheduler prepare result")
		}
		return nil
	}

	fillPool := func() error {
		for !aborted && nextToStart < len(group) && inFlight < maxParallel {
			// Re-read later modes after ordered commits so registry changes can create a barrier.
			if nextToStart > 0 && mode == ModeParallel {
				nextMode, err := pipeline.stageExecutionMode(group[nextToStart].input)
				if err != nil {
					return err
				}
				if nextMode.Kind != ModeParallel {
					break
				}
			}
			if err := startCall(nextToStart); err != nil {
				return err
			}
			nextToStart++
			if err := failed(); err != nil {
				return err
			}
			if err := commitReady(); err != nil {
				return err
			}
			if err := failed(); err != nil {
				return err
			}
			// Abort may arrive while pre-execute awaits.
			if signal.Err() != nil {
				aborted = true
			}
		}
		return nil
	}

	run := func() error {
		if err := fillPool(); err != nil {
			return err
		}
		for inFlight > 0 {
			receive(<-done)
			// Settled dispatches commit together in model order.
		drain:
			for {
				select {
				case item := <-done:
					receive(item)
				default:
					break drain
				}
			}
			if err := failed(); err != nil {
				return err
			}
			if err := commitReady(); err != nil {
				return err
			}
			if err := failed(); err != nil {
				return err
			}
			// Abort may arrive while a tool or ordered commit awaits.
			if signal.Err() != nil {
				aborted = true
			}
			if err := fillPool(); err != nil {
				return err
			}
		}
		return nil
	}

	if err := run(); err != nil {
		noteFailure(err)
		for inFlight > 0 {
			receive(<-done)
		}
		// DSH commits every settled call in model order before surfacing the
		// first scheduler failure, so a sibling that finished before the
		// failure keeps its result instead of being replaced by the step's
		// conservative recovery record. A stage double that always fails for
		// one call simply fails again here; the retry has no other effect.
		_ = commitReady()
		return groupOutcome{}, failed()
	}

	if aborted {
		// Started calls and accepted context settle first; every remaining
		// model call then receives an ordered synthetic result.
		for _, call := range group[started:] {
			if err := settlement.skip(call.block); err != nil {
				return groupOutcome{}, err
			}
		}
		return groupOutcome{consumed: len(group), aborted: true, concluded: concluded}, nil
	}
	if committed != started {
		return groupOutcome{}, errors.New("tool-call scheduler: uncommitted settled calls")
	}
	return groupOutcome{consumed: started, concluded: concluded}, nil
}

// batchSettlement collects committed results and optionally appends their
// durable Session events.
type batchSettlement struct {
	input    ToolBatchInput
	results  []ToolCallResult
	contexts []llm.Message
}

func (s *batchSettlement) start(block llm.ContentBlock) (*session.SessionSeq, error) {
	if s.input.Log == nil {
		return nil, nil
	}
	if s.input.Agent == nil {
		return nil, errors.New("ToolBatchInput.Log requires Agent")
	}
	event, err := s.input.Agent.Session().Append(session.EventToolCall, session.ToolCallData{
		Turn: s.input.Log.Turn, Step: s.input.Log.Step, CallID: block.ID, Name: block.Name, Arguments: block.Arguments,
	}, nil)
	if err != nil {
		return nil, err
	}
	seq := event.Seq
	return &seq, nil
}

func (s *batchSettlement) commit(block llm.ContentBlock, result ToolExecutionResult, callSeq *session.SessionSeq) error {
	if s.input.Log != nil {
		if s.input.Agent == nil {
			return errors.New("ToolBatchInput.Log requires Agent")
		}
		data := session.ToolResultData{
			Turn:    s.input.Log.Turn,
			Step:    s.input.Log.Step,
			Message: llm.CreateToolResultMessage(llm.ToolResultMessageInput{CallID: block.ID, Content: result.Content, IsError: result.IsError}),
			Meta:    result.Meta,
		}
		if result.Error != nil && result.Error.Info != nil {
			data.Error = &session.ToolResultError{Name: result.Error.Info.Name, Code: result.Error.Info.Code, Reason: result.Error.Info.Reason}
		}
		surface := &session.SurfaceIntent{SurfaceOp: session.AppendOp}
		if callSeq != nil {
			surface.SourceEventSeqs = []session.SessionSeq{*callSeq}
		}
		if _, err := s.input.Agent.Session().Append(session.EventToolResult, data, surface); err != nil {
			return err
		}
	}
	s.results = append(s.results, ToolCallResult{CallID: block.ID, Result: result})
	s.contexts = append(s.contexts, result.AdditionalContexts...)
	return nil
}

func (s *batchSettlement) skip(block llm.ContentBlock) error {
	seq, err := s.start(block)
	if err != nil {
		return err
	}
	return s.commit(block, toolAbortedBeforeDispatchResult(nil), seq)
}

func (s *batchSettlement) result(concluded *bool) ToolBatchResult {
	value := false
	if concluded != nil {
		value = *concluded
	} else {
		for _, result := range s.results {
			if result.Result.ConcludesTurn {
				value = true
			}
		}
	}
	results := s.results
	if results == nil {
		results = []ToolCallResult{}
	}
	contexts := s.contexts
	if contexts == nil {
		contexts = []llm.Message{}
	}
	return ToolBatchResult{Results: results, AdditionalContexts: contexts, Concluded: value}
}
