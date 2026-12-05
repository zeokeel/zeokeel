// Port of DSH packages/experimental/liveshare/src/host/viewer-dispatch.ts.
//
// Dispatch of one reader's viewer requests to the owner's own Connection and
// gateway. Endpoint classification, the source and child write paths, streams,
// page assets, and the request entry all live here. Each handler re-reads the
// share's lifecycle and the policy's write refusal at the points the original
// order required, and every resource it opens is tracked by viewer-lifecycle.

package liveshare

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol"
)

// RequestedOperationID is the caller's stable identifier for one logical fork
// request.
func RequestedOperationID(envelope any) string {
	request, ok := ViewerRequestTarget(envelope)
	if !ok {
		return ""
	}
	if explicit, ok := request["operationId"].(string); ok && explicit != "" {
		return explicit
	}
	record, ok := asRecordValue(envelope)
	if !ok {
		return ""
	}
	if rpcID, ok := record["rpcId"].(string); ok && rpcID != "" {
		return "rpc:" + rpcID
	}
	return ""
}

// RequestedRpcID is the correlation id of one request envelope.
func RequestedRpcID(envelope any) string {
	record, ok := asRecordValue(envelope)
	if !ok {
		return ""
	}
	rpcID, _ := record["rpcId"].(string)
	return rpcID
}

// RequestedBoundary is the completed-history prefix one fork request asks its
// child to branch from.
func RequestedBoundary(body any) (int64, bool) {
	request, ok := ViewerRequestTarget(body)
	if !ok {
		return 0, false
	}
	value, ok := safeIntegerValue(request["atSeq"])
	if !ok || value < 0 {
		return 0, false
	}
	return value, true
}

// RequestedSessionID is the Session one prompt, cancel, or fork envelope names.
func RequestedSessionID(envelope any) string {
	request, ok := ViewerRequestTarget(envelope)
	if !ok {
		return ""
	}
	sessionID, _ := request["sessionId"].(string)
	return sessionID
}

// RequestedAddressSession is the ordinary Session a `session/page` or
// `session/follow` request addresses.
func RequestedAddressSession(envelope any) string {
	request, ok := ViewerRequestTarget(envelope)
	if !ok {
		return ""
	}
	address, ok := asRecordValue(request["address"])
	if !ok {
		return ""
	}
	if kind, _ := address["kind"].(string); kind != "session" {
		return ""
	}
	sessionID, _ := address["sessionId"].(string)
	return sessionID
}

// ViewerDispatchDeps are the host services one dispatched viewer request reads.
type ViewerDispatchDeps struct {
	// Deps are the host services the reader was built with.
	Deps ViewerReadDeps
	// Lifecycle is the lifecycle state, refusal answers, and resources.
	Lifecycle *ViewerLifecycle
	// Fork is the fork orchestration.
	Fork func() *ViewerFork
}

// ViewerDispatch is the one entry a viewer reader exposes.
type ViewerDispatch struct {
	deps      ViewerReadDeps
	lifecycle *ViewerLifecycle
	fork      func() *ViewerFork
}

// NewViewerDispatch builds the request dispatch for one viewer reader.
func NewViewerDispatch(input ViewerDispatchDeps) *ViewerDispatch {
	return &ViewerDispatch{deps: input.Deps, lifecycle: input.Lifecycle, fork: input.Fork}
}

// sessionsOf reads the source Sessions one share serves.
func (d *ViewerDispatch) sessionsOf(shareID string) []string {
	return d.deps.SharedSessionIDs(shareID)
}

// dispatch performs one ordinary owner call for one admitted viewer.
func (d *ViewerDispatch) dispatch(ctx context.Context, path string, body any, shareID string,
	actor liveshareprotocol.ShareRpcActor) (ViewerAnswer, error) {
	if ctx != nil && ctx.Err() != nil {
		return ViewerAnswer{}, context.Cause(ctx)
	}
	if d.deps.Connection == nil {
		return ViewerAnswer{Status: 503, Body: map[string]any{"error": "viewer-read-unavailable"}}, nil
	}
	handler := d.deps.Connection.CreateSharedFetchHandler("/api")
	peer := d.lifecycle.PeerFor(shareID, actor)
	if handler == nil || peer == nil {
		return ViewerAnswer{Status: 503, Body: map[string]any{"error": "viewer-read-unavailable"}}, nil
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return ViewerAnswer{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://liveshare.internal"+path, bytes.NewReader(payload))
	if err != nil {
		return ViewerAnswer{}, err
	}
	request.Header.Set("content-type", "application/json")
	response, err := handler.Fetch(request, peer)
	if err != nil {
		return ViewerAnswer{}, err
	}
	text, readErr := readAll(response.Body)
	if readErr != nil {
		text = nil
	}
	var value any
	if len(text) > 0 {
		if err := json.Unmarshal(text, &value); err != nil {
			value = nil
		}
	}
	if value != nil {
		return ViewerAnswer{Status: response.Status, Body: value}, nil
	}
	if response.Status == http.StatusForbidden || response.Status == http.StatusNotFound {
		return ViewerAnswer{Status: response.Status, Body: map[string]any{
			"error": "owner-route-not-shared",
			"hint":  "The owner route is available to the owner only. Register the method as a Typert Remote so LiveShare can authorize the viewer call."}}, nil
	}
	return ViewerAnswer{Status: response.Status, Body: map[string]any{"error": "invalid-owner-response"}}, nil
}

// answerSourceWrite answers one prompt or cancel a viewer sent to the share's
// own Session.
func (d *ViewerDispatch) answerSourceWrite(ctx context.Context, shareID, action, path string, body any,
	actor liveshareprotocol.ShareRpcActor, source string) (ViewerAnswer, error) {
	if refused := d.lifecycle.ShareRefusal(shareID, actor); refused != nil {
		return *refused, nil
	}
	before := d.lifecycle.AccessRefusal(shareID, actor, action, source, true)
	// Driving the source Session runs the viewer's input against the owner's
	// machine, so it happens only while the layer that confines that Session is
	// installed and usable.
	if before != nil && errorCodeOf(before) != "source-write-unavailable" {
		return *before, nil
	}
	if before != nil {
		prepared := d.deps.PrepareSource != nil
		if d.deps.PrepareSource != nil {
			if err := d.deps.PrepareSource(ctx, source); err != nil {
				prepared = false
			}
		}
		if refused := d.lifecycle.ShareRefusal(shareID, actor); refused != nil {
			return *refused, nil
		}
		after := d.lifecycle.AccessRefusal(shareID, actor, action, source, true)
		if after != nil && errorCodeOf(after) == "source-write-unavailable" {
			body := map[string]any{"error": "source-write-unavailable",
				"message":  "this host could not confine the shared session, so it cannot drive it",
				"prepared": prepared, "session": "known"}
			if d.deps.SourceRefusal != nil {
				if reason := d.deps.SourceRefusal(shareID, source); reason != "" {
					body["reason"] = reason
				}
			}
			return ViewerAnswer{Status: 403, Body: body}, nil
		}
		if after != nil {
			return *after, nil
		}
	}
	if err := d.lifecycle.RefreshAdmission(shareID, ctx); err != nil {
		return ViewerAnswer{}, err
	}
	if refused := d.lifecycle.TrustedState(shareID, actor, action, source); refused != nil {
		return *refused, nil
	}
	answer, err := d.dispatch(ctx, path, body, shareID, actor)
	if err != nil {
		return ViewerAnswer{}, err
	}
	// Re-checked after the await: a share that stopped allowing writes while
	// this ran must not be recorded as having served it.
	if refused := d.lifecycle.ShareRefusal(shareID, actor); refused != nil {
		return *refused, nil
	}
	after := d.lifecycle.AccessRefusal(shareID, actor, action, source, true)
	if after != nil && errorCodeOf(after) == "source-write-unavailable" {
		return ViewerAnswer{Status: 403, Body: map[string]any{"error": "source-write-unavailable",
			"message": "the shared session stopped being confined while this request ran"}}, nil
	}
	if after != nil {
		return *after, nil
	}
	return answer, nil
}

// answerChildWrite drives only the asserted viewer's fork of this share while
// its execution limit is installed.
func (d *ViewerDispatch) answerChildWrite(ctx context.Context, shareID, endpoint, path string, body any,
	actor liveshareprotocol.ShareRpcActor) (ViewerAnswer, error) {
	if refused := d.lifecycle.ShareRefusal(shareID, actor); refused != nil {
		return *refused, nil
	}
	target := RequestedSessionID(body)
	if target == "" {
		return d.dispatch(ctx, path, body, shareID, actor)
	}
	// The policy's snapshot rule decides before anything is resumed.
	if unattributed := d.lifecycle.AccessRefusal(shareID, actor, endpoint, target, false); unattributed != nil {
		return *unattributed, nil
	}
	if endpoint == ReaderWritePrompt {
		decision := ForkPromptDecision{Code: ForkPromptRefusalCeilingUninstalled,
			Message: "this host has no fork registry"}
		if d.deps.Forks != nil {
			decision = d.deps.Forks.AllowsPrompt(target, forkCreatorOf(actor))
		}
		// The one refusal a cold child still deserves a chance at is a missing
		// limit: preparing it is what installs that limit.
		preparing := !decision.OK && decision.Code == ForkPromptRefusalCeilingUninstalled && d.deps.PrepareChild != nil
		prepared := decision
		if preparing {
			prepared = d.fork().PrepareColdChild(ctx, target, actor, decision)
		}
		if refused := d.lifecycle.ShareRefusal(shareID, actor); refused != nil {
			return *refused, nil
		}
		// Re-authorize after preparation.
		if racing := d.lifecycle.AccessRefusal(shareID, actor, endpoint, target, false); racing != nil {
			return *racing, nil
		}
		if !prepared.OK {
			return ViewerAnswer{Status: 403, Body: map[string]any{"error": prepared.Code, "message": prepared.Message}}, nil
		}
	}
	if err := d.lifecycle.RefreshAdmission(shareID, ctx); err != nil {
		return ViewerAnswer{}, err
	}
	if refused := d.lifecycle.ShareRefusal(shareID, actor); refused != nil {
		return *refused, nil
	}
	if refused := d.lifecycle.AccessRefusal(shareID, actor, endpoint, target, true); refused != nil {
		return *refused, nil
	}
	// A body carrying both `sessionId` and `address` names two Session
	// identities, so the Gateway's Session resolver refuses it as invalid
	// resources before the target operation runs.
	return d.dispatch(ctx, path, body, shareID, actor)
}

// answerCall classifies and forwards one viewer call.
func (d *ViewerDispatch) answerCall(ctx context.Context, shareID, path string, body any,
	actor liveshareprotocol.ShareRpcActor) (ViewerAnswer, error) {
	// Classify and forward one normalized target, never the raw string:
	// `/api/session/./fork` or a query suffix would otherwise skip the fork
	// decision here.
	target := path
	endpoint := ""
	if parsed, err := url.ParseRequestURI(path); err == nil {
		target = parsed.Path
		if parsed.RawQuery != "" {
			target += "?" + parsed.RawQuery
		}
		if strings.HasPrefix(parsed.Path, "/api/") {
			endpoint = strings.TrimPrefix(parsed.Path, "/api/")
		}
	}
	// Forking is decided here as well as by the policy.
	if endpoint == "session/fork" {
		return d.fork().AnswerFork(ctx, shareID, target, body, actor)
	}
	if endpoint == ReaderWritePrompt || endpoint == ReaderWriteCancel {
		// A request naming one of the share's own source Sessions is decided by
		// the source path whatever the mode.
		sources := d.sessionsOf(shareID)
		if sources == nil {
			return ViewerAnswer{Status: 403, Body: map[string]any{"error": "share-not-found"}}, nil
		}
		requested := RequestedSessionID(body)
		if requested != "" {
			for _, source := range sources {
				if source == requested {
					return d.answerSourceWrite(ctx, shareID, endpoint, target, body, actor, requested)
				}
			}
		}
		return d.answerChildWrite(ctx, shareID, endpoint, target, body, actor)
	}
	if d.sessionsOf(shareID) == nil {
		return ViewerAnswer{Status: 404, Body: map[string]any{"error": "share-not-found"}}, nil
	}
	// A share this host still holds is not the same as a share that may still
	// serve: its deadline, a stop, and a grant that ended are decided here.
	if refused := d.lifecycle.ShareRefusal(shareID, actor); refused != nil {
		return *refused, nil
	}
	answer, err := d.dispatch(ctx, target, body, shareID, actor)
	if err != nil {
		return ViewerAnswer{}, err
	}
	if refused := d.lifecycle.ShareRefusal(shareID, actor); refused != nil {
		return *refused, nil
	}
	if endpoint == "session/list" {
		return d.fork().AnnotateSessionList(answer, shareID, actor), nil
	}
	// A branch page states its own branch facts.
	requested := ""
	if endpoint == "session/page" {
		requested = RequestedAddressSession(body)
	}
	lineage := (*ForkLineage)(nil)
	if requested != "" {
		lineage = d.fork().LineageFor(shareID, requested, actor)
	}
	if lineage == nil {
		return answer, nil
	}
	return d.fork().WithLineageAnswer(answer, *lineage), nil
}

// answerStreamOpen opens one viewer stream.
func (d *ViewerDispatch) answerStreamOpen(ctx context.Context, shareID string, id int64, endpoint string, payload any,
	actor liveshareprotocol.ShareRpcActor) (ViewerAnswer, error) {
	if d.sessionsOf(shareID) == nil {
		return ViewerAnswer{Status: 404, Body: map[string]any{"error": "share-not-found"}}, nil
	}
	// Refused before the opener runs, so a share that may not serve this viewer
	// costs no upstream subscription.
	if refused := d.lifecycle.ShareRefusal(shareID, actor); refused != nil {
		return *refused, nil
	}
	if d.deps.Gateway == nil {
		return ViewerAnswer{Status: 503, Body: map[string]any{"error": "viewer-read-unavailable"}}, nil
	}
	// Stream ids are the opening page's own numbering, so a live stream under
	// this key means two pages numbered a stream identically.
	if replaced := d.lifecycle.StreamOf(shareID, id); replaced != nil {
		if !sameActor(replaced.Actor, actor) {
			return ViewerReadOnlyAnswer(endpoint), nil
		}
	}
	if reserved := d.lifecycle.OpeningOf(shareID, id); reserved != nil && !sameActor(reserved.Actor, actor) {
		return ViewerReadOnlyAnswer(endpoint), nil
	}
	peer := d.lifecycle.PeerFor(shareID, actor)
	if peer == nil {
		return ViewerAnswer{Status: 503, Body: map[string]any{"error": "viewer-read-unavailable"}}, nil
	}
	d.lifecycle.Release(shareID, id)
	streamCtx, cancel := context.WithCancelCause(context.Background())
	reservation := &OpeningReservation{ShareID: shareID, Actor: actor, Cancel: cancel, Context: streamCtx}
	d.lifecycle.ReserveOpening(shareID, id, reservation)
	// The caller's cancellation aborts the opening.
	stopForward := context.AfterFunc(ctx, func() { cancel(context.Cause(ctx)) })
	wirePayload, err := json.Marshal(payload)
	if err != nil {
		stopForward()
		d.lifecycle.ReleaseOpening(shareID, id, reservation)
		return ViewerAnswer{}, err
	}
	values, openErr := d.deps.Gateway.Open(endpoint, wirePayload, EmptyViewerUplink{}, peer, streamCtx)
	stopForward()
	d.lifecycle.ReleaseOpening(shareID, id, reservation)
	refusedAfterOpen := d.lifecycle.ShareRefusal(shareID, actor)
	if refusedAfterOpen != nil {
		cancel(nil)
	}
	if streamCtx.Err() != nil {
		if values != nil {
			values.Close()
		}
		if ctx != nil && ctx.Err() != nil {
			return ViewerAnswer{}, context.Cause(ctx)
		}
		if refusedAfterOpen != nil {
			return *refusedAfterOpen, nil
		}
	}
	if openErr != nil || values == nil {
		return ViewerAnswer{Status: 200, Body: map[string]any{
			"failure": viewerStreamFailureOf(d.deps.Gateway.Failure(openErr))}}, nil
	}
	requested := ""
	if endpoint == "session/follow" {
		requested = RequestedAddressSession(payload)
	}
	stream := values
	if endpoint == "session/follow" || endpoint == "session/control" {
		stream = d.fork().WithLineageFrames(values, endpoint, requested, func(sessionID string) *ForkLineage {
			return d.fork().LineageFor(shareID, sessionID, actor)
		})
	}
	d.lifecycle.RegisterStream(&OpenStream{ShareID: shareID, ID: id, Endpoint: endpoint, Actor: actor,
		Cancel: cancel, Context: streamCtx, Stream: stream, LastPolledAt: time.Now()})
	return ViewerAnswer{Status: 200, Body: map[string]any{"opened": true}}, nil
}

// answerStreamNext polls one open stream.
func (d *ViewerDispatch) answerStreamNext(ctx context.Context, shareID string, id int64,
	actor liveshareprotocol.ShareRpcActor) (ViewerAnswer, error) {
	stream := d.lifecycle.StreamOf(shareID, id)
	if stream == nil || d.deps.Gateway == nil {
		return ViewerAnswer{Status: 404, Body: map[string]any{"error": "stream-not-found"}}, nil
	}
	// A poll belongs to the opening identity, and both identity and share
	// admission must still hold.
	if !sameActor(stream.Actor, actor) {
		return ViewerReadOnlyAnswer("stream-next"), nil
	}
	if refused := d.lifecycle.ShareRefusal(shareID, actor); refused != nil {
		d.lifecycle.Release(shareID, id)
		return *refused, nil
	}
	stream.LastPolledAt = time.Now()
	if ctx != nil && ctx.Err() != nil {
		return ViewerAnswer{}, context.Cause(ctx)
	}
	startedAt := time.Now()
	pending := stream.Pending
	if pending == nil {
		pending = startStreamPull(stream)
	}
	held := pollStream(ctx, pending, StreamPollHold, stream.Context)
	elapsed := time.Since(startedAt)
	if elapsed > StreamPollHold+StreamPollSlack {
		// This poll answers within its hold by construction, so a later answer
		// means this host was the slow hop.
	}
	refusedAfterPoll := d.lifecycle.ShareRefusal(shareID, actor)
	if refusedAfterPoll != nil || !d.lifecycle.StreamIsCurrent(shareID, id, stream) {
		if refusedAfterPoll != nil {
			return *refusedAfterPoll, nil
		}
		return ViewerAnswer{Status: 404, Body: map[string]any{"error": "stream-not-found"}}, nil
	}
	switch held.kind {
	case "aborted":
		if ctx != nil && ctx.Err() != nil {
			return ViewerAnswer{}, context.Cause(ctx)
		}
		return ViewerAnswer{}, context.Cause(stream.Context)
	case "pending":
		return ViewerAnswer{Status: 200, Body: map[string]any{"pending": true}}, nil
	case "failure":
		stream.Pending = nil
		d.lifecycle.Release(shareID, id)
		return ViewerAnswer{Status: 200, Body: map[string]any{
			"failure": viewerStreamFailureOf(d.deps.Gateway.Failure(held.err))}}, nil
	}
	stream.Pending = nil
	if !held.ok {
		d.lifecycle.Release(shareID, id)
		return ViewerAnswer{Status: 200, Body: map[string]any{"end": true}}, nil
	}
	// The value that ended the wait answers together with whatever the stream
	// queued behind it.
	values := d.drainStream(stream, held.value)
	if refusedAfterDrain := d.lifecycle.ShareRefusal(shareID, actor); refusedAfterDrain != nil ||
		!d.lifecycle.StreamIsCurrent(shareID, id, stream) {
		if refusedAfterDrain != nil {
			return *refusedAfterDrain, nil
		}
		return ViewerAnswer{Status: 404, Body: map[string]any{"error": "stream-not-found"}}, nil
	}
	return ViewerAnswer{Status: 200, Body: map[string]any{"values": values}}, nil
}

// drainStream collects the values one answer carries.
func (d *ViewerDispatch) drainStream(stream *OpenStream, first any) []any {
	batch := []any{first}
	for len(batch) < StreamBatchMax {
		pending := startStreamPull(stream)
		held := pollStream(nil, pending, StreamBatchWindow, stream.Context)
		if held.kind != "value" || !held.ok {
			return batch
		}
		stream.Pending = nil
		batch = append(batch, held.value)
	}
	return batch
}

// streamPullResult is one settled owned pull.
type streamPullResult struct {
	kind  string // "value", "failure", "pending", "aborted"
	value any
	ok    bool
	err   error
}

// startStreamPull starts one owned pull of stream and returns it.
func startStreamPull(stream *OpenStream) *streamPull {
	pull := &streamPull{done: make(chan struct{})}
	stream.Pending = pull
	go func() {
		value, ok, err := stream.Stream.Next(stream.Context)
		pull.value, pull.ok, pull.err = value, ok, err
		close(pull.done)
	}()
	return pull
}

// pollStream waits for one owned pull, bounded by time or cancellation.
func pollStream(caller context.Context, pull *streamPull, wait time.Duration, streamCtx context.Context) streamPullResult {
	if caller != nil && caller.Err() != nil {
		return streamPullResult{kind: "aborted", err: context.Cause(caller)}
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	var cancelled <-chan struct{}
	if streamCtx != nil {
		cancelled = streamCtx.Done()
	}
	select {
	case <-pull.done:
		if pull.err != nil {
			return streamPullResult{kind: "failure", err: pull.err}
		}
		return streamPullResult{kind: "value", value: pull.value, ok: pull.ok}
	case <-timer.C:
		return streamPullResult{kind: "pending"}
	case <-cancelled:
		return streamPullResult{kind: "aborted", err: context.Cause(streamCtx)}
	}
}

// Answer answers one request for one share.
func (d *ViewerDispatch) Answer(ctx context.Context, shareID string, request ViewerRequest,
	actor liveshareprotocol.ShareRpcActor) (ViewerAnswer, error) {
	if ctx != nil && ctx.Err() != nil {
		return ViewerAnswer{}, context.Cause(ctx)
	}
	callerSignal := ctx
	polledStream := (*OpenStream)(nil)
	if request.Op == "stream-next" {
		polledStream = d.lifecycle.StreamOf(shareID, request.ID)
	}
	var callCtx context.Context
	var cancelCall context.CancelCauseFunc
	var call *ViewerCall
	if request.Op == "call" {
		callCtx, cancelCall = context.WithCancelCause(context.Background())
		if ctx == nil {
			ctx = callCtx
		} else {
			mergedCtx, mergedCancel := context.WithCancelCause(context.Background())
			stop1 := context.AfterFunc(ctx, func() { mergedCancel(context.Cause(ctx)) })
			stop2 := context.AfterFunc(callCtx, func() { mergedCancel(context.Cause(callCtx)) })
			defer stop1()
			defer stop2()
			ctx = mergedCtx
		}
		call = d.lifecycle.BeginCall(shareID, actor, cancelCall, ctx)
	}
	abortStream := func() {
		if request.Op == "call" || request.Op == "asset" {
			return
		}
		stream := d.lifecycle.StreamOf(shareID, request.ID)
		var streamActor liveshareprotocol.ShareRpcActor
		if stream != nil {
			streamActor = stream.Actor
		} else if reserved := d.lifecycle.OpeningOf(shareID, request.ID); reserved != nil {
			streamActor = reserved.Actor
		} else {
			return
		}
		if sameActor(streamActor, actor) {
			d.lifecycle.Release(shareID, request.ID)
		}
	}
	stopAbort := context.AfterFunc(ctx, abortStream)
	defer stopAbort()
	if call != nil {
		defer d.lifecycle.EndCall(call)
	}
	// A reader asking for its page or opening a stream is about to receive its
	// own access snapshot: ask for this share's source to be prepared first.
	if (request.Op == "asset" || request.Op == "stream-open") && d.deps.PrepareSourceForReader != nil {
		d.deps.PrepareSourceForReader(shareID)
	}
	if err := d.lifecycle.RefreshAdmission(shareID, ctx); err != nil {
		return ViewerAnswer{}, err
	}
	if callerSignal != nil && callerSignal.Err() != nil {
		return ViewerAnswer{}, context.Cause(callerSignal)
	}
	if polledStream != nil && sameActor(polledStream.Actor, actor) {
		if refused := d.lifecycle.ShareRefusal(shareID, actor); refused != nil {
			if request.Op == "stream-next" && d.lifecycle.StreamOf(shareID, request.ID) == polledStream {
				d.lifecycle.Release(shareID, request.ID)
			}
			return *refused, nil
		}
	}
	var answer ViewerAnswer
	var err error
	switch request.Op {
	case "call":
		answer, err = d.answerCall(ctx, shareID, request.Path, request.Body, actor)
	case "stream-open":
		answer, err = d.answerStreamOpen(ctx, shareID, request.ID, request.Endpoint, request.Payload, actor)
	case "stream-next":
		answer, err = d.answerStreamNext(ctx, shareID, request.ID, actor)
	case "asset":
		if refused := d.lifecycle.ShareRefusal(shareID, actor); refused != nil {
			return *refused, nil
		}
		if !isViewerAssetPath(request.AssetPath) {
			return ViewerAnswer{Status: 404, Body: map[string]any{"error": "asset-not-found"}}, nil
		}
		if d.deps.ReadAsset == nil {
			return ViewerAnswer{Status: 503, Body: map[string]any{"error": "viewer-page-unavailable"}}, nil
		}
		peer := d.lifecycle.PeerFor(shareID, actor)
		if peer == nil {
			return ViewerAnswer{Status: 503, Body: map[string]any{"error": "viewer-page-unavailable"}}, nil
		}
		read, readErr := d.deps.ReadAsset(request.AssetPath, peer)
		if readErr != nil {
			return ViewerAnswer{}, readErr
		}
		// Only the document itself loses its manifest link.
		if request.AssetPath == "" {
			return withoutManifestLink(read), nil
		}
		return read, nil
	case "stream-cancel":
		var heldActor liveshareprotocol.ShareRpcActor
		if held := d.lifecycle.StreamOf(shareID, request.ID); held != nil {
			heldActor = held.Actor
		} else if reserved := d.lifecycle.OpeningOf(shareID, request.ID); reserved != nil {
			heldActor = reserved.Actor
		} else {
			d.lifecycle.Release(shareID, request.ID)
			return ViewerAnswer{Status: 200, Body: map[string]any{"cancelled": true}}, nil
		}
		if !sameActor(heldActor, actor) {
			return ViewerReadOnlyAnswer("stream-cancel"), nil
		}
		d.lifecycle.Release(shareID, request.ID)
		return ViewerAnswer{Status: 200, Body: map[string]any{"cancelled": true}}, nil
	default:
		return ViewerAnswer{}, fmt.Errorf("liveshare: unhandled viewer request %s", request.Op)
	}
	if err != nil {
		return ViewerAnswer{}, err
	}
	if callerSignal != nil && callerSignal.Err() != nil {
		return ViewerAnswer{}, context.Cause(callerSignal)
	}
	return answer, nil
}

// DispatchCall dispatches one plain owner call, which a fork uses.
func (d *ViewerDispatch) DispatchCall(ctx context.Context, path string, body any, shareID string,
	actor liveshareprotocol.ShareRpcActor) (ViewerAnswer, error) {
	return d.dispatch(ctx, path, body, shareID, actor)
}

// EmptyViewerUplink is the uplink of one read-only viewer stream.
type EmptyViewerUplink struct{}

// Next ends immediately: the viewer channel is request/poll only.
func (EmptyViewerUplink) Next(context.Context) (json.RawMessage, bool, error) { return nil, false, nil }

// Return stops reading.
func (EmptyViewerUplink) Return() {}

// errorCodeOf reads the refusal code one viewer answer carries.
func errorCodeOf(answer *ViewerAnswer) string {
	record, ok := asRecordValue(answer.Body)
	if !ok {
		return ""
	}
	code, _ := record["error"].(string)
	return code
}

// forkCreatorOf reads the fork creator identity one Relay actor carries.
func forkCreatorOf(actor liveshareprotocol.ShareRpcActor) ForkCreator {
	return ForkCreator{ProviderID: actor.ProviderID, TenantID: actor.TenantID, SubjectID: actor.SubjectID}
}

// viewerStreamFailureOf converts one carrier failure to the channel's shape.
func viewerStreamFailureOf(failure connection.ConnectionRpcFailure) map[string]any {
	details := map[string]any{}
	if record, ok := asRecordValue(failure.Details); ok {
		details = record
	}
	return map[string]any{"code": failure.Code, "message": failure.Message, "details": details}
}

// viewerTopLevelFiles are the exact top-level files of the served page.
var viewerTopLevelFiles = []string{"manifest.webmanifest", "favicon.svg", "favicon-dark.svg"}

// sourceMapExtension is a `.map` extension that ends one file name.
var sourceMapExtension = regexp.MustCompile(`\.map(?:[?&]|$)`)

// isViewerAssetPath reports whether one page-relative path names a resource of
// the served page.
func isViewerAssetPath(path string) bool {
	if namesSourceMap(path) {
		return false
	}
	if path == "" || path == "index.html" || strings.HasPrefix(path, "assets/") || strings.HasPrefix(path, "plugins/") {
		return true
	}
	pathname := path
	if index := strings.IndexByte(path, '?'); index >= 0 {
		pathname = path[:index]
	}
	for _, name := range viewerTopLevelFiles {
		if pathname == name {
			return true
		}
	}
	return false
}

// namesSourceMap reports whether one asset path names a source map.
func namesSourceMap(path string) bool {
	if sourceMapExtension.MatchString(path) {
		return true
	}
	if decoded, err := url.QueryUnescape(path); err == nil {
		return sourceMapExtension.MatchString(decoded)
	}
	return false
}

// withoutManifestLink drops the document's manifest link from one served
// viewer document.
func withoutManifestLink(answer ViewerAnswer) ViewerAnswer {
	if answer.Status != 200 {
		return answer
	}
	record, ok := asRecordValue(answer.Body)
	if !ok {
		return answer
	}
	contentType, okType := record["contentType"].(string)
	encoded, okBase64 := record["base64"].(string)
	if !okType || !okBase64 {
		return answer
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return answer
	}
	lines := strings.Split(string(raw), "\n")
	filtered := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.Contains(line, `rel="manifest"`) {
			continue
		}
		filtered = append(filtered, line)
	}
	stripped := strings.Join(filtered, "\n")
	if stripped == string(raw) {
		return answer
	}
	return ViewerAnswer{Status: 200, Body: map[string]any{"contentType": contentType,
		"base64": base64.StdEncoding.EncodeToString([]byte(stripped))}}
}

// describeViewerStreamCause describes one stream cause for a log line.
func describeViewerStreamCause(cause error) string {
	if cause == nil {
		return "unknown"
	}
	return cause.Error()
}

// assetBodyBytes is the decoded byte count of one served page resource.
func assetBodyBytes(body any) (int, bool) {
	record, ok := asRecordValue(body)
	if !ok {
		return 0, false
	}
	encoded, ok := record["base64"].(string)
	if !ok {
		return 0, false
	}
	padding := 0
	if strings.HasSuffix(encoded, "==") {
		padding = 2
	} else if strings.HasSuffix(encoded, "=") {
		padding = 1
	}
	return len(encoded)*3/4 - padding, true
}

// parseInt64Text parses one decimal text (log and test helper).
func parseInt64Text(value string) (int64, error) { return strconv.ParseInt(value, 10, 64) }

// readStreamText reads one response body as text.
func readStreamText(body io.Reader) string {
	raw, err := io.ReadAll(body)
	if err != nil {
		return ""
	}
	return string(raw)
}

// errViewerRequestCancelled is the cancellation cause pollStream reports.
var errViewerRequestCancelled = errors.New("Viewer request cancelled")
