// Port of DSH packages/experimental/liveshare/src/host/viewer-fork.ts.
//
// Fork orchestration for one viewer: ceiling decisions, child preparation,
// replay, and branch facts. The owner's own fork runs unchanged through the
// Gateway; this module decides whether it may run at all, records the child the
// owner created under the logical request so a retry after that record replays
// it, and records the child before anything can prompt it.

package liveshare

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol"
)

// ViewerForkDeps are the host services and orchestration one fork request
// reads.
type ViewerForkDeps struct {
	// Deps are the host services the reader was built with.
	Deps ViewerReadDeps
	// Lifecycle is the lifecycle refusal answers and enforcement records.
	Lifecycle *ViewerLifecycle
	// Dispatch is the request dispatch the owner's own fork is made through.
	Dispatch func() *ViewerDispatch
}

// forkInFlight is one fork request being served right now.
type forkInFlight struct {
	boundary int64
	done     chan struct{}
	answer   ViewerAnswer
	err      error
}

// ViewerFork is the fork orchestration one viewer reader exposes.
type ViewerFork struct {
	deps      ViewerReadDeps
	lifecycle *ViewerLifecycle
	dispatch  func() *ViewerDispatch

	mu       sync.Mutex
	inFlight map[string]*forkInFlight
}

// NewViewerFork builds the fork orchestration for one viewer reader.
func NewViewerFork(input ViewerForkDeps) *ViewerFork {
	return &ViewerFork{deps: input.Deps, lifecycle: input.Lifecycle, dispatch: input.Dispatch,
		inFlight: map[string]*forkInFlight{}}
}

// PrepareColdChild activates one cold child through the composition, then
// decides again.
func (f *ViewerFork) PrepareColdChild(ctx context.Context, childSessionID string, viewer liveshareprotocol.ShareRpcActor,
	previous ForkPromptDecision) ForkPromptDecision {
	if f.deps.PrepareChild != nil {
		if err := f.deps.PrepareChild(ctx, childSessionID); err != nil {
			return ForkPromptDecision{Code: ForkPromptRefusalPrepareFailed,
				Message: "preparing this fork failed: " + err.Error()}
		}
	}
	if f.deps.Forks == nil {
		return previous
	}
	return f.deps.Forks.AllowsPrompt(childSessionID, forkCreatorOf(viewer))
}

// AnswerFork answers one fork request from a viewer.
func (f *ViewerFork) AnswerFork(ctx context.Context, shareID, path string, body any,
	actor liveshareprotocol.ShareRpcActor) (ViewerAnswer, error) {
	share := (*ForkShareState)(nil)
	if f.deps.ForkStateOf != nil {
		share = f.deps.ForkStateOf(shareID)
	}
	if share == nil {
		return ViewerAnswer{Status: 404, Body: map[string]any{"error": "share-not-found"}}, nil
	}
	// Forking is the one write a viewer performs, so the share state is read
	// here exactly as a read endpoint reads it.
	if refusingShare := f.lifecycle.ShareRefusal(shareID, actor); refusingShare != nil {
		return *refusingShare, nil
	}
	sourceSessionID := RequestedSessionID(body)
	// A fork has to name the Session it branches from.
	if sourceSessionID == "" {
		return ViewerAnswer{Status: 400, Body: map[string]any{"error": "fork-session-required",
			"message": "a fork request must name the session it branches from"}}, nil
	}
	// A viewer's child is an ordinary Session the owner sees in the left
	// sidebar: an `origin` would hide it from the owner's lists.
	if request, ok := ViewerRequestTarget(body); ok {
		if _, present := request["origin"]; present {
			return ViewerAnswer{Status: 400, Body: map[string]any{"error": "fork-origin-unsupported",
				"message": "a viewer fork cannot set an origin"}}, nil
		}
	}
	atSeq, hasBoundary := RequestedBoundary(body)
	request := ForkRequest{ShareID: shareID, SourceSessionID: sourceSessionID,
		RequestKey: forkRequestKey(shareID, actor, sourceSessionID, atSeq, hasBoundary)}
	if hasBoundary {
		request.AtSeq = &atSeq
	}
	decision := DecideFork(share, request, nowTime())
	if !decision.OK {
		return ViewerAnswer{Status: 403, Body: map[string]any{"error": decision.Code,
			"message": decision.Message}}, nil
	}
	// The admission above ran first, so a served operation is only replayed for
	// a caller that is still admitted to a live share.
	identity := forkOperationIdentity(shareID, actor, sourceSessionID, RequestedOperationID(body))
	// A child identity is honoured only under a bound operation identity.
	if identity == "" && namesForkChildSessionID(body) {
		return ViewerAnswer{Status: 403, Body: map[string]any{"error": "fork-identity-required",
			"message": "naming a fork child requires an rpcId or operationId"}}, nil
	}
	if identity != "" {
		f.mu.Lock()
		pending := f.inFlight[identity]
		f.mu.Unlock()
		if pending != nil {
			if pending.boundary != decision.Boundary {
				return forkOperationConflict(), nil
			}
			<-pending.done
			if pending.err != nil {
				return ViewerAnswer{}, pending.err
			}
			return ViewerAnswer{Status: pending.answer.Status,
				Body: correlateForkAnswer(pending.answer.Body, RequestedRpcID(body))}, nil
		}
		if f.deps.Forks != nil {
			if settled := f.deps.Forks.OperationOf(identity); settled != nil {
				// A retry repeats the request it already made; the same identity
				// naming a different boundary is a different intent.
				if settled.Boundary != decision.Boundary {
					return forkOperationConflict(), nil
				}
				// An interrupted request that never created a child is not a
				// replay: it creates now.
				if settled.ChildSessionID != "" {
					if settled.Ready {
						return ViewerAnswer{Status: settled.Status,
							Body: correlateForkAnswer(settled.Body, RequestedRpcID(body))}, nil
					}
					return forkEnforcementFailed(settled.ChildSessionID), nil
				}
			}
		}
	}
	if identity == "" {
		return f.createFork(ctx, shareID, path, body, actor, sourceSessionID, decision)
	}
	pending := &forkInFlight{boundary: decision.Boundary, done: make(chan struct{})}
	f.mu.Lock()
	f.inFlight[identity] = pending
	f.mu.Unlock()
	answer, err := f.createFork(ctx, shareID, path, body, actor, sourceSessionID, decision)
	pending.answer, pending.err = answer, err
	close(pending.done)
	f.mu.Lock()
	delete(f.inFlight, identity)
	f.mu.Unlock()
	return answer, err
}

// createFork performs one fork and records its child.
func (f *ViewerFork) createFork(ctx context.Context, shareID, path string, body any,
	actor liveshareprotocol.ShareRpcActor, sourceSessionID string, decision ForkDecision) (ViewerAnswer, error) {
	identity := forkOperationIdentity(shareID, actor, sourceSessionID, RequestedOperationID(body))
	if identity != "" && f.deps.Forks != nil {
		if err := f.deps.Forks.ReserveOperation(identity, decision.Boundary); err != nil {
			return ViewerAnswer{}, err
		}
	}
	// The owner's fork request mints the child id itself, so the request body is
	// forwarded unchanged.
	answer, err := f.dispatch().DispatchCall(ctx, path, body, shareID, actor)
	if err != nil {
		return ViewerAnswer{}, err
	}
	childSessionID := forkedSessionID(answer)
	if childSessionID == "" {
		return answer, nil
	}
	if f.deps.Forks != nil {
		if err := f.deps.Forks.Record(ForkRecord{ChildSessionID: childSessionID, ShareID: shareID,
			SourceSessionID: sourceSessionID, Boundary: decision.Boundary, Creator: forkCreatorOf(actor),
			CreatedAt: isoTimestamp(nowTime())}); err != nil {
			return ViewerAnswer{}, err
		}
	}
	if f.deps.AccessChanged != nil {
		f.deps.AccessChanged()
	}
	// Register the child's limit before anything can prompt it.
	var installed func()
	if f.deps.EnforceChild != nil {
		write := shareMayWrite(f.deps.ForkStateOf, shareID)
		installed, err = f.deps.EnforceChild(ctx, childSessionID, write)
		if err != nil {
			installed = nil
		}
	}
	if installed != nil {
		f.lifecycle.HoldEnforcement(childSessionID, installed)
	}
	ready := installed != nil
	// The operation is recorded either way — the child exists, and a retry must
	// not fork a second one — but a record that could not be enforced never
	// answers as a success.
	if identity != "" && f.deps.Forks != nil {
		record := ForkOperation{Key: identity, ChildSessionID: childSessionID, Boundary: decision.Boundary, Ready: ready,
			Status: answer.Status}
		record.Body = answer.Body
		if !ready {
			failure := forkEnforcementFailed(childSessionID)
			record.Status = failure.Status
			record.Body = failure.Body
		}
		if err := f.deps.Forks.RecordOperation(record); err != nil {
			return ViewerAnswer{}, err
		}
	}
	if !ready {
		return forkEnforcementFailed(childSessionID), nil
	}
	return answer, nil
}

// shareMayWrite reports whether the share this child serves may write.
func shareMayWrite(forkStateOf func(string) *ForkShareState, shareID string) bool {
	if forkStateOf == nil {
		return false
	}
	share := forkStateOf(shareID)
	return share != nil && share.SessionMode != nil && *share.SessionMode == SessionModeWrite
}

// forkRequestKey is the stable key for one fork attempt.
func forkRequestKey(shareID string, actor liveshareprotocol.ShareRpcActor, sourceSessionID string, atSeq int64,
	hasBoundary bool) string {
	boundary := "end"
	if hasBoundary {
		boundary = strconv.FormatInt(atSeq, 10)
	}
	return strings.Join([]string{shareID, actor.ProviderID, actor.TenantID, actor.SubjectID, sourceSessionID, boundary}, "\x00")
}

// namesForkChildSessionID reports whether one fork envelope names a child
// identity itself.
func namesForkChildSessionID(envelope any) bool {
	request, ok := ViewerRequestTarget(envelope)
	if !ok {
		return false
	}
	childSessionID, _ := request["childSessionId"].(string)
	return childSessionID != ""
}

// correlateForkAnswer re-wraps a recorded answer for the request replaying it.
func correlateForkAnswer(recorded any, rpcID string) any {
	record, ok := asRecordValue(recorded)
	if rpcID == "" || !ok {
		return recorded
	}
	if _, present := record["rpcId"]; !present {
		return recorded
	}
	copied := cloneRecord(record)
	copied["rpcId"] = rpcID
	return copied
}

// forkOperationIdentity is the identity of one logical fork request, "" when
// the caller named no operation.
func forkOperationIdentity(shareID string, actor liveshareprotocol.ShareRpcActor, sourceSessionID, operationID string) string {
	if operationID == "" {
		return ""
	}
	return strings.Join([]string{actor.ProviderID, actor.TenantID, actor.SubjectID, shareID, sourceSessionID, operationID}, "\x00")
}

// forkOperationConflict is the answer one operation id naming another boundary
// gets.
func forkOperationConflict() ViewerAnswer {
	return ViewerAnswer{Status: 409, Body: map[string]any{"error": "fork-operation-conflict",
		"message": "this request already created a fork at another boundary"}}
}

// forkEnforcementFailed is the answer for a fork whose child was created but
// could not be given read-only limits.
func forkEnforcementFailed(childSessionID string) ViewerAnswer {
	return ViewerAnswer{Status: 503, Body: map[string]any{"error": "fork-enforcement-failed",
		"message":   fmt.Sprintf("fork %s was created without read-only limits and cannot be driven", childSessionID),
		"sessionId": childSessionID}}
}

// forkedSessionID reads the child session id out of the owner's fork answer.
func forkedSessionID(answer ViewerAnswer) string {
	if answer.Status != 200 {
		return ""
	}
	body, ok := asRecordValue(answer.Body)
	if !ok {
		return ""
	}
	result, ok := asRecordValue(body["result"])
	if !ok {
		return ""
	}
	if okValue, _ := result["ok"].(bool); !okValue {
		return ""
	}
	value, ok := asRecordValue(result["value"])
	if !ok {
		return ""
	}
	sessionID, _ := value["sessionId"].(string)
	return sessionID
}

// AnnotateSessionList adds the branch facts this reader was given to its own
// forks in one `session/list` answer.
func (f *ViewerFork) AnnotateSessionList(answer ViewerAnswer, shareID string, actor liveshareprotocol.ShareRpcActor) ViewerAnswer {
	if answer.Status != 200 {
		return answer
	}
	body, ok := asRecordValue(answer.Body)
	if !ok {
		return answer
	}
	result, ok := asRecordValue(body["result"])
	if !ok {
		return answer
	}
	if okValue, _ := result["ok"].(bool); !okValue {
		return answer
	}
	value, ok := asRecordValue(result["value"])
	if !ok {
		return answer
	}
	items, ok := value["items"].([]any)
	if !ok {
		return answer
	}
	annotated := make([]any, 0, len(items))
	for _, item := range items {
		record, isRecord := asRecordValue(item)
		if !isRecord {
			annotated = append(annotated, item)
			continue
		}
		sessionID, _ := record["sessionId"].(string)
		lineage := (*ForkLineage)(nil)
		if sessionID != "" {
			lineage = f.LineageFor(shareID, sessionID, actor)
		}
		if lineage == nil {
			annotated = append(annotated, item)
			continue
		}
		copied := cloneRecord(record)
		copied["projections"] = listHintsWithForkLineage(record["projections"], *lineage)
		annotated = append(annotated, copied)
	}
	newValue := cloneRecord(value)
	newValue["items"] = annotated
	newResult := cloneRecord(result)
	newResult["value"] = newValue
	newBody := cloneRecord(body)
	newBody["result"] = newResult
	return ViewerAnswer{Status: answer.Status, Body: newBody}
}

// LineageFor returns the branch facts one reader was given for one Session.
func (f *ViewerFork) LineageFor(shareID, sessionID string, actor liveshareprotocol.ShareRpcActor) *ForkLineage {
	if f.deps.Forks == nil {
		return nil
	}
	child := f.deps.Forks.Find(sessionID)
	if child == nil || child.ShareID != shareID {
		return nil
	}
	if actorIdentityKey(actor) != liveshareprotocol.IdentityKeyOf(liveshareprotocol.IdentityTriple{
		ProviderID: child.Creator.ProviderID, TenantID: child.Creator.TenantID, SubjectID: child.Creator.SubjectID}) {
		return nil
	}
	value := ForkLineageValue(child.SourceSessionID)
	return &value
}

// withForkLineageValues adds the branch facts to one projection block.
func withForkLineageValues(block any, lineage ForkLineage) map[string]any {
	record := map[string]any{}
	if existing, ok := asRecordValue(block); ok {
		record = cloneRecord(existing)
	}
	values := map[string]any{}
	if existing, ok := asRecordValue(record["values"]); ok {
		values = cloneRecord(existing)
	}
	if _, ok := record["asOfSeq"].(float64); !ok {
		if _, isNumber := record["asOfSeq"].(int64); !isNumber {
			record["asOfSeq"] = 0
		}
	}
	values[ForkLineageKey] = lineage
	record["values"] = values
	return record
}

// listHintsWithForkLineage adds the branch facts to one list row's hints.
func listHintsWithForkLineage(block any, lineage ForkLineage) map[string]any {
	hints := withForkLineageValues(block, lineage)
	kind, _ := hints["kind"].(string)
	if kind == "sequenced" {
		hints["kind"] = "sequenced"
	} else {
		hints["kind"] = "cached"
	}
	return hints
}

// WithLineageAnswer adds the branch facts to one page's projection block.
func (f *ViewerFork) WithLineageAnswer(answer ViewerAnswer, lineage ForkLineage) ViewerAnswer {
	if answer.Status != 200 {
		return answer
	}
	body, ok := asRecordValue(answer.Body)
	if !ok {
		return answer
	}
	result, ok := asRecordValue(body["result"])
	if !ok {
		return answer
	}
	if okValue, _ := result["ok"].(bool); !okValue {
		return answer
	}
	value, ok := asRecordValue(result["value"])
	if !ok {
		return answer
	}
	newValue := cloneRecord(value)
	newValue["projections"] = withForkLineageValues(value["projections"], lineage)
	newResult := cloneRecord(result)
	newResult["value"] = newValue
	newBody := cloneRecord(body)
	newBody["result"] = newResult
	return ViewerAnswer{Status: answer.Status, Body: newBody}
}

// lineageStream wraps one carrier stream and annotates its projection blocks.
type lineageStream struct {
	inner     gateway.RemoteStream
	endpoint  string
	requested string
	lineageOf func(sessionID string) *ForkLineage
}

// WithLineageFrames adds the branch facts wherever a relayed stream carries a
// projection block.
func (f *ViewerFork) WithLineageFrames(values gateway.RemoteStream, endpoint, requested string,
	lineageOf func(sessionID string) *ForkLineage) gateway.RemoteStream {
	return &lineageStream{inner: values, endpoint: endpoint, requested: requested, lineageOf: lineageOf}
}

// Next returns the next annotated frame.
func (l *lineageStream) Next(ctx context.Context) (any, bool, error) {
	value, ok, err := l.inner.Next(ctx)
	if err != nil || !ok {
		return value, ok, err
	}
	frame, isRecord := asRecordValue(value)
	if !isRecord {
		return value, true, nil
	}
	if l.endpoint == "session/follow" {
		var lineage *ForkLineage
		if l.requested != "" {
			lineage = l.lineageOf(l.requested)
		}
		if kind, _ := frame["type"].(string); kind == "snapshot" && lineage != nil {
			copied := cloneRecord(frame)
			copied["projections"] = withForkLineageValues(frame["projections"], *lineage)
			return copied, true, nil
		}
		return frame, true, nil
	}
	// `session/control` carries one baseline block per Session the controller
	// let this reader see.
	valueRecord, ok := asRecordValue(frame["value"])
	if !ok {
		return frame, true, nil
	}
	projections, ok := asRecordValue(valueRecord["projections"])
	if !ok {
		return frame, true, nil
	}
	if kind, _ := frame["type"].(string); kind != "baseline" {
		return frame, true, nil
	}
	annotated := map[string]any{}
	for sessionID, block := range projections {
		lineage := l.lineageOf(sessionID)
		if lineage == nil {
			annotated[sessionID] = block
			continue
		}
		annotated[sessionID] = withForkLineageValues(block, *lineage)
	}
	newValue := cloneRecord(valueRecord)
	newValue["projections"] = annotated
	copied := cloneRecord(frame)
	copied["value"] = newValue
	return copied, true, nil
}

// Close stops the wrapped stream.
func (l *lineageStream) Close() { l.inner.Close() }

// isoTimestamp renders one time the way Date#toISOString does.
func isoTimestamp(value time.Time) string {
	return value.UTC().Format("2006-01-02T15:04:05.000Z")
}
