// Port of DSH packages/compaction/compaction-basic/src/region.ts.
//
// Surface retention selection and the shared log-recorded compaction
// transaction for automatic open-turn and manual idle-session compaction.

package compactionbasic

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"github.com/zeokeel/zeokeel/packages/compaction/compaction"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	tokenmeter "github.com/zeokeel/zeokeel/packages/llm/token-meter"
	"github.com/zeokeel/zeokeel/packages/util/crypto"
)

// RegionDependencies are the conversation meter and dynamically dispatched
// summarizer hook.
type RegionDependencies struct {
	Meter     *tokenmeter.TokenMeter
	Summarize func(input SummarizationInput, s *session.Session, signal context.Context) (SummaryResult, error)
	Recover   func(err error, s *session.Session, sourceEventSeqs []session.SessionSeq, signal context.Context) (bool, error)
}

// SurfaceSelection is one validated inclusive span of current surface
// positions.
type SurfaceSelection struct {
	Start        session.SessionSeq
	End          session.SessionSeq
	StartIdx     int
	EndIdx       int
	ShadowedSeqs []session.SessionSeq
}

// PreparedCompaction is a selection with its priced snapshot and replay input.
type PreparedCompaction struct {
	SurfaceSelection
	Measurement             tokenmeter.TokenMeasurement
	SelectedNodes           []tokenmeter.TokenSurfaceNode
	ShadowedTokenCount      int
	ShadowedRouteTokenCount int
	Input                   SummarizationInput
}

// CompactionTransactionOptions configures one transaction.
type CompactionTransactionOptions struct {
	// OwnerCurrentTurn derives a numbered owner; false writes a standalone
	// bracket.
	OwnerCurrentTurn bool
	// WholeSurface requires the whole surface to survive summarization;
	// otherwise only the selected span must.
	WholeSurface bool
	// Flush is the optional durability checkpoint after a closed bracket.
	Flush func() error
	// SourceCommandID is the manual command that initiated the transaction ("").
	SourceCommandID commands.CommandId
}

// SurfaceChangedError rejects a summary whose replacement boundaries are no
// longer the ones it was built from.
type SurfaceChangedError struct{ Message string }

func (e *SurfaceChangedError) Error() string { return e.Message }

func newSurfaceChanged(message string) *SurfaceChangedError {
	return &SurfaceChangedError{Message: message}
}

// systemHead returns the `system/message` holding surface node 0, or nil.
func systemHead(s *session.Session, headSeq session.SessionSeq) *session.SessionEvent {
	//nolint:staticcheck // DSH: existing Session history read; migration deferred.
	event, ok := s.EventAt(headSeq)
	if !ok || event.Type != session.EventSystemMessage {
		return nil
	}
	return &event
}

// SelectCompactableRange resolves the next range starting at the first
// non-system surface node while retaining a priced recent tail and never
// splitting an assistant tool-call/result pair.
func SelectCompactableRange(s *session.Session, measurement tokenmeter.TokenMeasurement, retainTokens int) (start, end session.SessionSeq, ok bool, err error) {
	pricedNodes := measurement.Nodes
	if len(pricedNodes) == 0 {
		return 0, 0, false, nil
	}
	surfaceNodes := s.Surface().Nodes()
	if len(surfaceNodes) != len(pricedNodes) {
		return 0, 0, false, errors.New("compaction: token-meter surface does not match the current session surface")
	}
	for index, seq := range surfaceNodes {
		if seq != pricedNodes[index].Seq {
			return 0, 0, false, errors.New("compaction: token-meter surface does not match the current session surface")
		}
	}
	firstIdx := 0
	if systemHead(s, surfaceNodes[0]) != nil {
		firstIdx = 1
	}
	accumulated := 0
	keepFromIdx := len(pricedNodes)
	for index := len(pricedNodes) - 1; index >= 0; index-- {
		accumulated += pricedNodes[index].Tokens
		keepFromIdx = index
		if accumulated >= retainTokens {
			break
		}
	}
	if keepFromIdx <= firstIdx {
		return 0, 0, false, nil
	}
	for keepFromIdx > firstIdx {
		balanced, err := compaction.ToolPairingBalancedBefore(s, surfaceNodes[keepFromIdx])
		if err != nil {
			return 0, 0, false, err
		}
		if balanced {
			break
		}
		keepFromIdx--
	}
	if keepFromIdx <= firstIdx {
		return 0, 0, false, nil
	}
	return surfaceNodes[firstIdx], surfaceNodes[keepFromIdx-1], true, nil
}

// CompactSurfaceRegion runs the single compaction transaction over one
// selected positional span.
func CompactSurfaceRegion(
	dependencies RegionDependencies,
	s *session.Session,
	start, end session.SessionSeq,
	options CompactionTransactionOptions,
	signal context.Context,
) (compaction.CompactionResult, error) {
	manual := !options.OwnerCurrentTurn
	if manual {
		if err := contextAbort(signal); err != nil {
			return compaction.CompactionResult{}, err
		}
	}
	selection, err := validateSurfaceRegion(s, start, end)
	if err != nil {
		return compaction.CompactionResult{}, err
	}
	entryState, err := inspectCompactionEntryState(s)
	if err != nil {
		return compaction.CompactionResult{}, err
	}
	if err := assertCompactionInactive(entryState, "compaction"); err != nil {
		return compaction.CompactionResult{}, err
	}
	var owner *int
	if manual {
		if entryState.OpenTurn != nil {
			return compaction.CompactionResult{}, compaction.NewManualCompactionError(
				compaction.ErrBusy, "manual compaction: the session already has an open turn", nil)
		}
	} else {
		if entryState.OpenTurn == nil {
			return compaction.CompactionResult{}, errors.New(
				"compactRegion: no open turn — automatic compaction events must be enclosed in a turn")
		}
		owner = entryState.OpenTurn
	}

	compactionID := compaction.CompactionId(crypto.RandomUUID())
	lifecycle := compaction.StartData{CompactionID: compactionID, SourceCommandID: options.SourceCommandID, Turn: owner}
	startEvent, err := s.Append(compaction.EventStart, lifecycle, nil)
	if err != nil {
		return compaction.CompactionResult{}, err
	}
	assertStable := assertWholeSurfaceUnchanged
	if !options.WholeSurface {
		assertStable = assertSelectedSpanStable
	}

	var failure error
	var failureStage string
	var flushFailure error
	var result *compaction.CompactionResult
	closed, closing := false, false
	failureStage = "summary"

	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				failure = panicAsError(recovered)
				failureStage = "commit"
				if !closing {
					closing = true
				}
			}
		}()
		prepared, prepErr := prepareCompaction(dependencies, s, selection)
		if prepErr != nil {
			failure = prepErr
			return
		}
		summarized, sumErr := summarizeCompaction(dependencies, s, prepared, compactionID, options.SourceCommandID, assertStable, signal)
		if sumErr != nil {
			failure = sumErr
			return
		}
		if manual {
			if abortErr := contextAbort(signal); abortErr != nil {
				failure = abortErr
				return
			}
		}
		if stableErr := assertStable(dependencies, s, summarized.PreparedCompaction); stableErr != nil {
			failure = stableErr
			return
		}
		failureStage = "commit"
		closing = true
		pending, commitErr := commitCompactionBody(s, startEvent, compactionID, options.SourceCommandID, summarized)
		if commitErr != nil {
			failure = commitErr
			failureStage = "commit"
			return
		}
		closing = true
		lifecycleEnd := compaction.EndData{CompactionID: compactionID, SourceCommandID: options.SourceCommandID, Turn: owner}
		endEvent, endErr := s.Append(compaction.EventEnd, lifecycleEnd, nil)
		if endErr != nil {
			failure = endErr
			failureStage = "commit"
			return
		}
		closed = true
		completed := pending
		completed.EndSeq = endEvent.Seq
		result = &completed
	}()

	if failure != nil && !closed && !closing {
		// Exactly one close attempt; a failed close deliberately leaves the
		// unmatched start detectable. A failure inside the commit body after
		// the summary event already recorded its own close candidate, so it is
		// not retried here.
		lifecycleEnd := compaction.EndData{
			CompactionID: compactionID, SourceCommandID: options.SourceCommandID, Turn: owner,
			Error: ptr(errorChain(failure)),
		}
		if _, closeErr := s.Append(compaction.EventEnd, lifecycleEnd, nil); closeErr != nil {
			failure = closeErr
			failureStage = "commit"
		} else {
			closed = true
		}
	}

	if closed && options.Flush != nil {
		if flushErr := options.Flush(); flushErr != nil {
			flushFailure = flushErr
		}
	}

	if manual {
		if abortErr := contextAbort(signal); abortErr != nil {
			return compaction.CompactionResult{}, abortErr
		}
	}
	if failure != nil {
		if manual {
			return compaction.CompactionResult{}, throwManualFailure(failure, failureStage)
		}
		return compaction.CompactionResult{}, failure
	}
	if flushFailure != nil {
		return compaction.CompactionResult{}, compaction.NewManualCompactionError(
			compaction.ErrPersistence, "manual compaction durability checkpoint failed", flushFailure)
	}
	if result == nil {
		return compaction.CompactionResult{}, errors.New("compaction committed without a result")
	}
	return *result, nil
}

// panicAsError converts one recovered panic into an error.
func panicAsError(recovered any) error {
	if err, ok := recovered.(error); ok {
		return err
	}
	return fmt.Errorf("%v", recovered)
}

// errorChain renders DSH `errorChain(error)`: the message, then each cause.
func errorChain(err error) string {
	message := err.Error()
	for cause := errors.Unwrap(err); cause != nil; cause = errors.Unwrap(cause) {
		message += ": " + cause.Error()
	}
	return message
}

// throwManualFailure classifies one closed manual attempt without weakening
// cancellation precedence.
func throwManualFailure(failure error, stage string) error {
	if stage == "commit" {
		return compaction.NewManualCompactionError(compaction.ErrCommit, "manual compaction did not commit cleanly", failure)
	}
	var changed *SurfaceChangedError
	if errors.As(failure, &changed) {
		return compaction.NewManualCompactionError(compaction.ErrChanged, "the compacted history changed during manual compaction", failure)
	}
	return compaction.NewManualCompactionError(compaction.ErrSummary, "manual compaction could not produce a smaller summary", failure)
}

// CompactionEntryState is the inspected open-turn, compaction, and seed state.
type CompactionEntryState struct {
	OpenTurn                 *int
	UnmatchedCompactionStart *session.SessionEvent
	LatestEndSeedSeq         *session.SessionSeq
}

// assertCompactionInactive rejects a durable unmatched compaction marker.
func assertCompactionInactive(state CompactionEntryState, stage string) error {
	if state.UnmatchedCompactionStart == nil {
		return nil
	}
	if state.LatestEndSeedSeq != nil && *state.LatestEndSeedSeq > state.UnmatchedCompactionStart.Seq {
		return nil
	}
	return compaction.NewManualCompactionError(compaction.ErrBusy,
		stage+": compaction already in progress; the session compaction lock is already active", nil)
}

// AssertNoActiveCompaction rechecks the durable compaction lock.
func AssertNoActiveCompaction(s *session.Session, stage string) error {
	state, err := inspectCompactionEntryState(s)
	if err != nil {
		return err
	}
	return assertCompactionInactive(state, stage)
}

// validateSurfaceRegion validates one requested surface-position span.
func validateSurfaceRegion(s *session.Session, start, end session.SessionSeq) (SurfaceSelection, error) {
	nodes := s.Surface().Nodes()
	startIdx, endIdx := -1, -1
	for index, seq := range nodes {
		if seq == start {
			startIdx = index
		}
		if seq == end {
			endIdx = index
		}
	}
	if startIdx == -1 {
		return SurfaceSelection{}, fmt.Errorf("compactRegion: start seq %d not found in surface", start)
	}
	if endIdx == -1 {
		return SurfaceSelection{}, fmt.Errorf("compactRegion: end seq %d not found in surface", end)
	}
	if startIdx > endIdx {
		return SurfaceSelection{}, fmt.Errorf(
			"compactRegion: start seq %d (position %d) is after end seq %d (position %d) on the surface",
			start, startIdx, end, endIdx)
	}
	if startIdx == 0 && systemHead(s, nodes[0]) != nil {
		return SurfaceSelection{}, errors.New("compactRegion: the selected range includes the protected initial system message")
	}
	if ok, err := compaction.ToolPairingBalancedBefore(s, nodes[startIdx]); err != nil {
		return SurfaceSelection{}, err
	} else if !ok {
		return SurfaceSelection{}, fmt.Errorf(
			"compactRegion: start seq %d is not a balanced boundary (would split a step's tool-call/result pair)", start)
	}
	if ok, err := compaction.ToolPairingBalancedAfter(s, nodes[endIdx]); err != nil {
		return SurfaceSelection{}, err
	} else if !ok {
		return SurfaceSelection{}, fmt.Errorf(
			"compactRegion: end seq %d is not a balanced boundary (would split a step, or the step is still open)", end)
	}
	return SurfaceSelection{
		Start: start, End: end, StartIdx: startIdx, EndIdx: endIdx,
		ShadowedSeqs: append([]session.SessionSeq{}, nodes[startIdx:endIdx+1]...),
	}, nil
}

// prepareCompaction snapshots pricing and replay input for a validated range.
func prepareCompaction(dependencies RegionDependencies, s *session.Session, selection SurfaceSelection) (PreparedCompaction, error) {
	measurement, err := dependencies.Meter.Measure(s, nil)
	if err != nil {
		return PreparedCompaction{}, err
	}
	selected := append([]tokenmeter.TokenSurfaceNode{}, measurement.Nodes[selection.StartIdx:selection.EndIdx+1]...)
	if len(selected) != len(selection.ShadowedSeqs) {
		return PreparedCompaction{}, newSurfaceChanged("compaction: selected surface changed before summarization began")
	}
	for index, node := range selected {
		if node.Seq != selection.ShadowedSeqs[index] {
			return PreparedCompaction{}, newSurfaceChanged("compaction: selected surface changed before summarization began")
		}
	}
	prepared := PreparedCompaction{SurfaceSelection: selection, Measurement: measurement, SelectedNodes: selected}
	for _, node := range selected {
		prepared.ShadowedTokenCount += node.HeuristicTokens
		prepared.ShadowedRouteTokenCount += node.Tokens
	}
	input, err := buildSummarizationInput(s, selection.ShadowedSeqs)
	if err != nil {
		return PreparedCompaction{}, err
	}
	prepared.Input = input
	return prepared, nil
}

// SummarizedCompaction is a prepared and summarized transaction.
type SummarizedCompaction struct {
	PreparedCompaction
	SummaryResult
	CheckpointMessage llm.Message
}

// summarizeCompaction runs the summarizer and frames its replacement
// checkpoint.
func summarizeCompaction(
	dependencies RegionDependencies,
	s *session.Session,
	prepared PreparedCompaction,
	compactionID compaction.CompactionId,
	sourceCommandID commands.CommandId,
	assertStable func(RegionDependencies, *session.Session, PreparedCompaction) error,
	signal context.Context,
) (SummarizedCompaction, error) {
	var summaryResult SummaryResult
	for {
		if err := contextAbort(signal); err != nil {
			return SummarizedCompaction{}, err
		}
		result, err := dependencies.Summarize(prepared.Input, s, signal)
		if err == nil {
			summaryResult = result
			break
		}
		if signal != nil && signal.Err() != nil {
			return SummarizedCompaction{}, err
		}
		if stableErr := assertStable(dependencies, s, prepared); stableErr != nil {
			return SummarizedCompaction{}, stableErr
		}
		if dependencies.Recover != nil {
			recovered, recoverErr := dependencies.Recover(err, s, prepared.ShadowedSeqs, signal)
			if recoverErr != nil {
				return SummarizedCompaction{}, recoverErr
			}
			if !recovered {
				return SummarizedCompaction{}, err
			}
		} else {
			return SummarizedCompaction{}, err
		}
		selection, reselectErr := validateSurfaceRegion(s, prepared.Start, prepared.End)
		if reselectErr != nil {
			return SummarizedCompaction{}, reselectErr
		}
		prepared, reselectErr = prepareCompaction(dependencies, s, selection)
		if reselectErr != nil {
			return SummarizedCompaction{}, reselectErr
		}
	}
	checkpointMessage := llm.CreateUserMessage(FrameSummary(summaryResult.Summary),
		compaction.CompactCheckpointSource(compactionID, sourceCommandID))
	framedTokens := dependencies.Meter.EstimateMessage(checkpointMessage)
	if framedTokens >= prepared.ShadowedRouteTokenCount {
		return SummarizedCompaction{}, fmt.Errorf(
			"summary is not smaller than the shadowed content (%d estimated framed tokens >= %d)",
			framedTokens, prepared.ShadowedRouteTokenCount)
	}
	return SummarizedCompaction{
		PreparedCompaction: prepared,
		SummaryResult:      summaryResult,
		CheckpointMessage:  checkpointMessage,
	}, nil
}

// assertWholeSurfaceUnchanged rejects a summary prepared against any earlier
// surface generation.
func assertWholeSurfaceUnchanged(dependencies RegionDependencies, s *session.Session, prepared PreparedCompaction) error {
	current, err := dependencies.Meter.Measure(s, nil)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(current.Nodes, prepared.Measurement.Nodes) {
		return newSurfaceChanged("compaction: session surface changed during summarization")
	}
	return nil
}

// assertSelectedSpanStable requires only that the selected span remain the same
// present, contiguous, equally priced, balanced replacement target.
func assertSelectedSpanStable(dependencies RegionDependencies, s *session.Session, prepared PreparedCompaction) error {
	current, err := validateSurfaceRegion(s, prepared.Start, prepared.End)
	if err != nil {
		return newSurfaceChanged("compaction: the selected span is no longer a valid replacement target")
	}
	if !reflect.DeepEqual(current.ShadowedSeqs, prepared.ShadowedSeqs) {
		return newSurfaceChanged("compaction: the selected span changed during summarization")
	}
	measurement, err := dependencies.Meter.Measure(s, nil)
	if err != nil {
		return err
	}
	measured := measurement.Nodes[current.StartIdx : current.EndIdx+1]
	if !reflect.DeepEqual(measured, prepared.SelectedNodes) {
		return newSurfaceChanged("compaction: the selected span was rewritten during summarization")
	}
	return nil
}

// commitCompactionBody appends one completed summary record and replacement
// body without yielding.
func commitCompactionBody(
	s *session.Session,
	startEvent session.SessionEvent,
	compactionID compaction.CompactionId,
	sourceCommandID commands.CommandId,
	summarized SummarizedCompaction,
) (compaction.CompactionResult, error) {
	summary := compaction.SummaryData{
		CompactionID:       compactionID,
		SourceCommandID:    sourceCommandID,
		Summary:            summarized.Summary,
		ShadowedRange:      compaction.ShadowedRange{Start: summarized.Start, End: summarized.End},
		ShadowedSeqs:       append([]session.SessionSeq{}, summarized.ShadowedSeqs...),
		ShadowedTokenCount: float64(summarized.ShadowedTokenCount),
		Provider:           summarized.Provider,
		Model:              summarized.Model,
		MaxTokens:          summarized.MaxTokens,
		Usage:              summarized.Usage,
		RawOutput:          summarized.RawOutput,
		LlmStreamCall:      summarized.LlmStreamCall,
	}
	summaryEvent, err := s.Append(compaction.EventSummary, summary, nil)
	if err != nil {
		return compaction.CompactionResult{}, err
	}
	sources := append([]session.SessionSeq{startEvent.Seq, summaryEvent.Seq}, summarized.ShadowedSeqs...)
	if _, err := s.Append(session.EventUserMessage, summarized.CheckpointMessage, &session.SurfaceIntent{
		SurfaceOp:       session.ReplaceOp(summarized.Start, summarized.End),
		SourceEventSeqs: sources,
	}); err != nil {
		return compaction.CompactionResult{}, err
	}
	return compaction.CompactionResult{
		CompactionID:       summary.CompactionID,
		SourceCommandID:    sourceCommandID,
		StartSeq:           startEvent.Seq,
		SummarySeq:         summaryEvent.Seq,
		Summary:            summarized.Summary,
		ShadowedRange:      summary.ShadowedRange,
		ShadowedSeqs:       summary.ShadowedSeqs,
		ShadowedTokenCount: summary.ShadowedTokenCount,
	}, nil
}

// buildSummarizationInput reconstructs the last routed request's cacheable
// prefix for the shadowed region.
func buildSummarizationInput(s *session.Session, shadowedSeqs []session.SessionSeq) (SummarizationInput, error) {
	header := s.RequestHeader()
	var headMessage *llm.Message
	surfaceNodes := s.Surface().Nodes()
	if len(surfaceNodes) > 0 {
		if head := systemHead(s, surfaceNodes[0]); head != nil {
			message, err := s.DeriveEventMessage(*head)
			if err != nil {
				return SummarizationInput{}, err
			}
			headMessage = message
		}
	}
	regionMessages := []llm.Message{}
	for _, seq := range shadowedSeqs {
		//nolint:staticcheck // DSH: existing Session history read; migration deferred.
		event, ok := s.EventAt(seq)
		if !ok {
			continue
		}
		message, err := s.DeriveEventMessage(event)
		if err != nil {
			return SummarizationInput{}, err
		}
		if message != nil {
			regionMessages = append(regionMessages, *message)
		}
	}
	input := SummarizationInput{}
	if header != nil && len(header.Tools) > 0 {
		input.Tools = append([]llm.ToolSchema{}, header.Tools...)
	}
	if headMessage == nil {
		input.Messages = regionMessages
	} else {
		input.Messages = append([]llm.Message{*headMessage}, regionMessages...)
	}
	return input, nil
}

// inspectCompactionEntryState inspects open-turn, unmatched-compaction, and
// latest seed-boundary state independently.
func inspectCompactionEntryState(s *session.Session) (CompactionEntryState, error) {
	var state CompactionEntryState
	openTurnKnown, compactionKnown := false, false
	for seq := int(s.Seq()) - 1; seq >= 0; seq-- {
		//nolint:staticcheck // DSH: existing Session history read; migration deferred.
		event, ok := s.EventAt(session.SessionSeq(seq))
		if !ok {
			continue
		}
		if state.LatestEndSeedSeq == nil && event.Type == session.EventEndSeed {
			value := event.Seq
			state.LatestEndSeedSeq = &value
		}
		if !compactionKnown {
			if event.Type == compaction.EventStart {
				copied := event
				state.UnmatchedCompactionStart = &copied
				compactionKnown = true
			} else if event.Type == compaction.EventEnd {
				compactionKnown = true
			}
		}
		if !openTurnKnown {
			if event.Type == session.EventTurnStart {
				data, err := session.DecodeData[session.TurnStartData](event)
				if err != nil {
					return CompactionEntryState{}, err
				}
				value := data.Turn
				state.OpenTurn = &value
				openTurnKnown = true
			} else if event.Type == session.EventTurnEnd {
				openTurnKnown = true
			}
		}
		if openTurnKnown && compactionKnown && state.LatestEndSeedSeq != nil {
			break
		}
	}
	return state, nil
}

// contextAbort is DSH `signal.throwIfAborted()`: the abort reason itself
// (`AbortSignal.reason`), not the flattened cancellation error.
func contextAbort(signal context.Context) error {
	return compaction.SignalReason(signal)
}
