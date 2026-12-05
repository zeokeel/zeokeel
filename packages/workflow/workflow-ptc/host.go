// Port of DSH packages/workflow/workflow-ptc/src/host.ts.
//
// Workflow child ownership and progress over the shared sandboxed PTC
// executor. Cancellation stops the program immediately; settlement waits for
// its managed process and every admitted child startup/disposal. Engine unload
// does not invalidate the captured runtime or subagent handles.

package workflowptc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/packages/workflow/workflow"
)

// GuestHostGlobal is the PTC binding namespace the guest reads.
const GuestHostGlobal = "workflowHost"

// guestURLPrefix is DSH's data-URL carrier for the guest source.
const guestURLPrefix = "data:text/javascript,"

// guestProgram is DSH's `PROGRAM`: import the guest module and run it.
var guestProgram = func() string {
	return "const { runWorkflowGuest } = await import(" + jsonString(guestURL()) + "); return await runWorkflowGuest(workflowHost);"
}()

// guestURL is the encoded guest module URL.
func guestURL() string {
	return guestURLPrefix + encodeURIComponent(guestSource)
}

// programFor returns the guest program in one runtime program format.
func programFor(format ptcruntime.PtcProgramFormat) string {
	switch format {
	case ptcruntime.FormatRepl:
		return "await (async () => {\n" + guestProgram + "\n})()"
	case ptcruntime.FormatScript:
		return "(async () => {\n" + guestProgram + "\n})()"
	case ptcruntime.FormatScopedRepl:
		return "await (async () => {\n" + guestProgram + "\n})()"
	default:
		return guestProgram
	}
}

// ExecutionObserver receives the run's progress as the guest reports it.
type ExecutionObserver struct {
	Phase      func(title string)
	Log        func(message string)
	AgentStart func(info workflow.WorkflowAgentInfo)
	AgentEnd   func(info workflow.WorkflowAgentEndInfo)
}

// errLosslessJSON is DSH `json()`'s failure: the PTC wire only carries
// lossless JSON (snapshotJsonValue).
var errLosslessJSON = errors.New("workflow binding value must be lossless JSON")

// childRecord is one published child owned by the run.
type childRecord struct {
	callID   int
	run      *subagent.Activation
	disposal chan struct{}
	once     sync.Once
}

// run is one holder-owned workflow execution.
type run struct {
	ctx       cordis.Context
	subagents *subagent.Runtime
	workdir   *workingdirectory.WorkingDirectoryService
	runtime   ptcruntime.PtcRuntime
	id        string
	meta      workflow.WorkflowMeta
	parent    agent.Agent
	init      WorkerInit
	provider  string
	policy    sandbox.SandboxExecutionPolicy

	observer ExecutionObserver
	external context.Context

	// controller cancels the program and every child.
	controller context.Context
	cancel     context.CancelCauseFunc

	mu           sync.Mutex
	children     map[int]*childRecord
	liveAgents   map[int]workflow.WorkflowAgentInfo
	started      int
	terminal     bool
	cancelReason string
	pending      sync.WaitGroup

	cwdOnce sync.Once
	cwd     string
	cwdErr  error

	result      workflow.WorkflowResult
	resultReady chan struct{}
	disposeOnce sync.Once
	disposed    chan struct{}
}

// newRun builds one run and starts driving it.
func newRun(
	ctx cordis.Context,
	subagentsHandle *subagent.Runtime,
	workdir *workingdirectory.WorkingDirectoryService,
	runtime ptcruntime.PtcRuntime,
	id string,
	meta workflow.WorkflowMeta,
	parent agent.Agent,
	init WorkerInit,
	provider string,
	policy sandbox.SandboxExecutionPolicy,
	observer ExecutionObserver,
	external context.Context,
) *run {
	controller, cancel := context.WithCancelCause(context.Background())
	r := &run{
		ctx: ctx, subagents: subagentsHandle, workdir: workdir, runtime: runtime,
		id: id, meta: meta, parent: parent, init: init, provider: provider, policy: policy,
		observer: observer, external: external, controller: controller, cancel: cancel,
		children: map[int]*childRecord{}, liveAgents: map[int]workflow.WorkflowAgentInfo{},
		resultReady: make(chan struct{}), disposed: make(chan struct{}),
	}
	if external != nil {
		if external.Err() != nil {
			r.cancelRun("workflow signal aborted")
		} else {
			go func() {
				select {
				case <-external.Done():
					r.cancelRun("workflow signal aborted")
				case <-r.controller.Done():
				case <-r.resultReady:
				}
			}()
		}
	}
	go r.drive()
	return r
}

// ID is the run id.
func (r *run) ID() string { return r.id }

// Meta is the validated meta block.
func (r *run) Meta() workflow.WorkflowMeta { return r.meta }

// Result blocks until the run settles.
func (r *run) Result() workflow.WorkflowResult {
	<-r.resultReady
	return r.result
}

// Cancel stops the script and aborts pending and published children.
func (r *run) Cancel(reason string) {
	if reason == "" {
		reason = "workflow cancelled"
	}
	r.cancelRun(reason)
}

// Dispose cancels unfinished work and awaits program and child cleanup.
func (r *run) Dispose() error {
	r.Cancel("workflow disposed")
	r.disposeOnce.Do(func() {
		go func() {
			<-r.resultReady
			close(r.disposed)
		}()
	})
	<-r.disposed
	return nil
}

// cancelRun records the first cancellation cause and aborts the program.
func (r *run) cancelRun(reason string) {
	r.mu.Lock()
	if r.terminal || r.cancelReason != "" {
		r.mu.Unlock()
		return
	}
	r.cancelReason = reason
	children := make([]*childRecord, 0, len(r.children))
	for _, record := range r.children {
		children = append(children, record)
	}
	r.mu.Unlock()
	r.cancel(errors.New(reason))
	for _, record := range children {
		go func(record *childRecord) { _ = r.disposeChild(record) }(record)
	}
}

// requireActive fails once the controller is cancelled.
func (r *run) requireActive() error {
	if err := r.controller.Err(); err != nil {
		return context.Cause(r.controller)
	}
	return nil
}

// resolveCwd resolves the run's working directory once.
func (r *run) resolveCwd() (string, error) {
	r.cwdOnce.Do(func() {
		if r.workdir == nil {
			r.cwdErr = errors.New("workflow-ptc: the workingDirectory service is unavailable")
			return
		}
		r.cwd, r.cwdErr = r.workdir.Ensure(r.controller, r.parent)
	})
	return r.cwd, r.cwdErr
}

// drive executes the guest and settles the run.
func (r *run) drive() {
	result := r.execute()
	r.mu.Lock()
	r.terminal = true
	r.result = result
	r.mu.Unlock()
	close(r.resultReady)
}

// execute runs one program and settles its result.
func (r *run) execute() (result workflow.WorkflowResult) {
	defer func() {
		reason := r.reason()
		r.mu.Lock()
		r.terminal = true
		r.mu.Unlock()
		// DSH aborts the run controller as the result settles ("workflow
		// settled") so pending child startups and children honoring only the
		// request signal wind down before `workflow/end` fires. The recorded
		// cancellation cause is left alone: a completed run stays completed.
		r.cancel(errors.New("workflow settled"))
		for _, record := range r.snapshotChildren() {
			go func(record *childRecord) { _ = r.disposeChild(record) }(record)
		}
		r.pending.Wait()
		for _, record := range r.snapshotChildren() {
			_ = r.disposeChild(record)
		}
		r.mu.Lock()
		r.children = map[int]*childRecord{}
		live := make([]workflow.WorkflowAgentInfo, 0, len(r.liveAgents))
		for _, info := range r.liveAgents {
			live = append(live, info)
		}
		r.liveAgents = map[int]workflow.WorkflowAgentInfo{}
		r.mu.Unlock()
		// The live set was already cleared above; report directly rather than
		// through endAgent, whose liveness fence would drop every entry.
		for _, info := range live {
			r.reportAgentEnd(workflow.WorkflowAgentEndInfo{WorkflowAgentInfo: info, Outcome: workflow.AgentCancelled})
		}
		if reason != "" {
			cancelled := r.cancelledResult()
			result = cancelled
		}
	}()
	cwd, err := r.resolveCwd()
	if err != nil {
		if reason := r.reason(); reason != "" {
			return r.cancelledResult()
		}
		return workflow.WorkflowResult{StopReason: workflow.StopError, Error: RenderThrown(err)}
	}
	if err := r.requireActive(); err != nil {
		return r.cancelledResult()
	}
	if r.runtime.SandboxMode() == "" && r.policy.Mode != sandbox.ModeDangerFullAccess {
		message := fmt.Sprintf("workflow runtime cannot enforce the %s file policy", r.policy.Mode)
		if reason := r.reason(); reason != "" {
			return r.cancelledResult()
		}
		return workflow.WorkflowResult{StopReason: workflow.StopError, Error: message}
	}
	request := ptcruntime.PtcRunRequest{
		Program:   programFor(r.runtime.ProgramFormat()),
		Bindings:  []ptcruntime.PtcBindingNamespace{{Global: GuestHostGlobal, Functions: r.bindings()}},
		Cwd:       cwd,
		NoTimeout: true,
		Signal:    r.controller,
	}
	if r.runtime.SandboxMode() != "" {
		policy := r.policy
		request.SandboxPolicy = &policy
	}
	spec, err := r.runtime.Resolve(request)
	if err != nil {
		r.mu.Lock()
		started := r.started
		r.mu.Unlock()
		return workflow.WorkflowResult{StopReason: workflow.StopError, Error: RenderThrown(err), AgentsStarted: started}
	}
	outcome, err := r.runtime.Run(spec)
	r.mu.Lock()
	r.terminal = true
	started := r.started
	r.mu.Unlock()
	if err != nil {
		if reason := r.reason(); reason != "" {
			return r.cancelledResult()
		}
		return workflow.WorkflowResult{StopReason: workflow.StopError, Error: RenderThrown(err), AgentsStarted: started}
	}
	if reason := r.reason(); reason != "" {
		return r.cancelledResult()
	}
	if outcome.Error != nil {
		return workflow.WorkflowResult{
			StopReason:    workflow.StopError,
			Error:         fmt.Sprintf("workflow execution failed (%s): %s", outcome.Error.Kind, outcome.Error.Message),
			AgentsStarted: started,
		}
	}
	value, err := r.workflowResult(outcome.Value)
	if err != nil {
		return workflow.WorkflowResult{StopReason: workflow.StopError, Error: RenderThrown(err), AgentsStarted: started}
	}
	return value
}

// reason reports the recorded cancellation cause.
func (r *run) reason() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cancelReason
}

// cancelledResult builds the cancelled outcome.
func (r *run) cancelledResult() workflow.WorkflowResult {
	r.mu.Lock()
	reason := r.cancelReason
	started := r.started
	r.mu.Unlock()
	return workflow.WorkflowResult{
		Value:         nil,
		StopReason:    workflow.StopCancelled,
		Error:         "workflow run cancelled: " + reason,
		AgentsStarted: started,
	}
}

// snapshotChildren copies the live child records.
func (r *run) snapshotChildren() []*childRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	records := make([]*childRecord, 0, len(r.children))
	for _, record := range r.children {
		records = append(records, record)
	}
	return records
}

// bindings builds the guest host functions.
func (r *run) bindings() map[string]ptcruntime.PtcBindingFunction {
	return map[string]ptcruntime.PtcBindingFunction{
		"begin": func(context.Context, any) (any, error) {
			if err := r.requireActive(); err != nil {
				return nil, err
			}
			return r.initData()
		},
		"startChild": func(c context.Context, args any) (any, error) {
			request, err := childRequest(args)
			if err != nil {
				return nil, err
			}
			r.pending.Add(1)
			defer r.pending.Done()
			return r.startChild(c, request)
		},
		"childResult": func(c context.Context, args any) (any, error) {
			record, err := r.childRecord(args)
			if err != nil {
				return nil, err
			}
			r.pending.Add(1)
			defer r.pending.Done()
			return r.childResult(c, record)
		},
		"disposeChild": func(_ context.Context, args any) (any, error) {
			record, err := r.childRecord(args)
			if err != nil {
				return nil, err
			}
			if err := r.disposeChild(record); err != nil {
				return nil, err
			}
			return nil, nil
		},
		"progress": func(_ context.Context, args any) (any, error) {
			events, err := progressBatch(args)
			if err != nil {
				return nil, err
			}
			for _, event := range events {
				if err := r.onProgress(event); err != nil {
					return nil, err
				}
			}
			return nil, nil
		},
	}
}

// initData renders the worker initialization JSON.
func (r *run) initData() (any, error) {
	encoded, err := json.Marshal(r.init)
	if err != nil {
		// DSH's `json()` rejects any value outside lossless JSON.
		return nil, errLosslessJSON
	}
	var data any
	if err := json.Unmarshal(encoded, &data); err != nil {
		return nil, errLosslessJSON
	}
	return data, nil
}

// childRecord reads one live child reference.
func (r *run) childRecord(value any) (*childRecord, error) {
	if err := r.requireActive(); err != nil {
		return nil, err
	}
	fields, err := objectValue(value)
	if err != nil {
		return nil, err
	}
	callID, ok := safeInteger(fields["callId"])
	if !ok {
		return nil, errors.New("workflow child call id must be an integer")
	}
	r.mu.Lock()
	record := r.children[callID]
	r.mu.Unlock()
	if record == nil {
		return nil, errors.New("workflow child call is not active")
	}
	return record, nil
}

// startChild publishes one child through the configured provider.
func (r *run) startChild(c context.Context, request ChildStartRequest) (any, error) {
	if err := r.requireActive(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.started++
	callID := r.started
	r.mu.Unlock()
	cwd, err := r.resolveCwd()
	if err != nil {
		return nil, err
	}
	spec := subagent.ActivationSpec{
		Provider: r.provider,
		Label:    fmt.Sprintf("%s child %d", r.meta.Name, callID),
		Delivery: subagent.DeliveryCaller,
		Signal:   r.controller,
		Cwd:      cwd,
		Prompt:   []llm.ContentBlock{llm.TextBlock(request.Prompt)},
		Parent:   r.parent,
	}
	if request.Schema != nil {
		spec.OutputSchema = request.Schema
	}
	if request.Provider != "" || request.Model != "" {
		spec.AgentOptions = &agent.AgentOptions{Provider: request.Provider, Model: request.Model}
	}
	activation, err := r.subagents.StartActivation(spec)
	if err != nil {
		return nil, err
	}
	record := &childRecord{callID: callID, run: activation, disposal: make(chan struct{})}
	r.mu.Lock()
	r.children[callID] = record
	r.mu.Unlock()
	// A provider can publish after the signal fired while startup was pending.
	if err := r.requireActive(); err != nil {
		_ = r.disposeChild(record)
		return nil, errors.New("workflow child started after cancellation")
	}
	return map[string]any{"callId": callID, "childId": string(activation.ChildID)}, nil
}

// childResult waits for one child's terminal result.
func (r *run) childResult(c context.Context, record *childRecord) (any, error) {
	if err := r.requireActive(); err != nil {
		return nil, err
	}
	type outcome struct {
		value subagent.Result
		err   error
	}
	done := make(chan outcome, 1)
	go func() {
		value, err := record.run.Result.Wait(c)
		done <- outcome{value: value, err: err}
	}()
	select {
	case settled := <-done:
		if settled.err != nil {
			return nil, settled.err
		}
		return r.childResultValue(settled.value)
	case <-r.controller.Done():
		return nil, context.Cause(r.controller)
	}
}

// childResultValue projects one subagent result onto the guest's JSON shape.
func (r *run) childResultValue(value subagent.Result) (any, error) {
	projection := ChildResult{Output: value.Output, StopReason: string(value.StopReason)}
	if value.HasStructured {
		projection.Structured = value.Structured
		projection.HasStructured = true
	}
	encoded, err := json.Marshal(projection)
	if err != nil {
		// DSH's `json()` snapshots the value first and fails with this message
		// when it is outside lossless JSON (a provider that put a function or
		// another non-JSON value in its result).
		return nil, errLosslessJSON
	}
	var data any
	if err := json.Unmarshal(encoded, &data); err != nil {
		return nil, errLosslessJSON
	}
	// The wire shape omits `structured` when the provider did not honor it.
	if fields, ok := data.(map[string]any); ok && !projection.HasStructured {
		delete(fields, "structured")
	}
	return data, nil
}

// disposeChild disposes one child exactly once.
func (r *run) disposeChild(record *childRecord) error {
	record.once.Do(func() {
		if record.run.Dispose != nil {
			if err := record.run.Dispose(); err != nil {
				r.ctx.Logger().Warn("workflow-ptc: child dispose failed: "+RenderThrown(err), nil)
			}
		}
		close(record.disposal)
		r.mu.Lock()
		delete(r.children, record.callID)
		r.mu.Unlock()
	})
	<-record.disposal
	return nil
}

// onProgress applies one validated progress event.
func (r *run) onProgress(event WorkflowProgress) error {
	if err := r.requireActive(); err != nil {
		return err
	}
	switch event.Type {
	case "phase":
		if r.observer.Phase != nil {
			r.observer.Phase(event.Title)
		}
	case "log":
		if r.observer.Log != nil {
			r.observer.Log(event.Message)
		}
	case "agent-start":
		if event.Info != nil {
			r.mu.Lock()
			r.liveAgents[event.Info.Seq] = *event.Info
			r.mu.Unlock()
			if r.observer.AgentStart != nil {
				r.observer.AgentStart(*event.Info)
			}
		}
	case "agent-end":
		if event.End != nil {
			r.endAgent(*event.End)
		}
	default:
		return errors.New("invalid workflow progress event")
	}
	return nil
}

// endAgent reports one agent's settlement when it is still live.
func (r *run) endAgent(info workflow.WorkflowAgentEndInfo) {
	r.mu.Lock()
	if _, live := r.liveAgents[info.Seq]; !live {
		r.mu.Unlock()
		return
	}
	delete(r.liveAgents, info.Seq)
	r.mu.Unlock()
	r.reportAgentEnd(info)
}

// reportAgentEnd publishes one agent settlement to the observer.
func (r *run) reportAgentEnd(info workflow.WorkflowAgentEndInfo) {
	if r.observer.AgentEnd != nil {
		r.observer.AgentEnd(info)
	}
}

// workflowResult validates one guest result value.
func (r *run) workflowResult(value any) (workflow.WorkflowResult, error) {
	fields, err := objectValue(value)
	if err != nil {
		return workflow.WorkflowResult{}, err
	}
	stopReason, ok := fields["stopReason"].(string)
	if !ok || (stopReason != workflow.StopCompleted && stopReason != workflow.StopError && stopReason != workflow.StopCancelled) {
		return workflow.WorkflowResult{}, errors.New("invalid workflow stop reason")
	}
	agentsStarted, ok := safeInteger(fields["agentsStarted"])
	if !ok || agentsStarted < 0 {
		return workflow.WorkflowResult{}, errors.New("invalid workflow agent count")
	}
	if _, present := fields["value"]; !present {
		return workflow.WorkflowResult{}, errors.New("workflow result is missing its value")
	}
	result := workflow.WorkflowResult{Value: fields["value"], StopReason: stopReason, AgentsStarted: agentsStarted}
	if raw, present := fields["error"]; present {
		text, ok := raw.(string)
		if !ok {
			return workflow.WorkflowResult{}, errors.New("workflow error must be a string")
		}
		result.Error = text
	}
	if raw, present := fields["errorCode"]; present {
		code, ok := raw.(string)
		if !ok || !workflowErrorCodes[code] {
			return workflow.WorkflowResult{}, errors.New("invalid workflow error code")
		}
		result.ErrorCode = code
	}
	return result, nil
}

// workflowErrorCodes is every fatal code a guest may report.
var workflowErrorCodes = map[string]bool{
	workflow.SCRIPT_PARSE: true, workflow.META_INVALID: true, workflow.INVALID_ARGUMENT: true,
	workflow.UNSUPPORTED_OPTION: true, workflow.UNSUPPORTED_SCHEMA: true, workflow.AGENT_CAP: true,
	workflow.ITEM_CAP: true, workflow.AGENT_START: true, workflow.AGENT_RESULT: true,
	workflow.RESULT_UNSERIALIZABLE: true, workflow.CANCELLED: true, workflow.RUN_FAILED: true,
}

// childRequest validates one `startChild` binding argument.
func childRequest(value any) (ChildStartRequest, error) {
	fields, err := objectValue(value)
	if err != nil {
		return ChildStartRequest{}, err
	}
	prompt, err := textValue(fields["prompt"], "prompt")
	if err != nil {
		return ChildStartRequest{}, err
	}
	request := ChildStartRequest{Prompt: prompt}
	if raw, present := fields["provider"]; present {
		if request.Provider, err = textValue(raw, "provider"); err != nil {
			return ChildStartRequest{}, err
		}
	}
	if raw, present := fields["model"]; present {
		if request.Model, err = textValue(raw, "model"); err != nil {
			return ChildStartRequest{}, err
		}
	}
	if raw, present := fields["schema"]; present {
		schema, err := tools.AssertObjectJsonSchema(raw)
		if err != nil {
			return ChildStartRequest{}, err
		}
		request.Schema = schema
	}
	return request, nil
}

// progressBatch validates one `progress` binding argument.
func progressBatch(value any) ([]WorkflowProgress, error) {
	list, ok := value.([]any)
	if !ok {
		return nil, errors.New("workflow progress requires an array of events")
	}
	events := make([]WorkflowProgress, 0, len(list))
	for _, item := range list {
		event, err := progressEvent(item)
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, nil
}

// progressEvent validates one progress event.
func progressEvent(value any) (WorkflowProgress, error) {
	fields, err := objectValue(value)
	if err != nil {
		return WorkflowProgress{}, err
	}
	kind, _ := fields["type"].(string)
	switch kind {
	case "phase":
		title, err := textValue(fields["title"], "phase")
		if err != nil {
			return WorkflowProgress{}, err
		}
		return WorkflowProgress{Type: "phase", Title: title}, nil
	case "log":
		message, err := textValue(fields["message"], "log")
		if err != nil {
			return WorkflowProgress{}, err
		}
		return WorkflowProgress{Type: "log", Message: message}, nil
	case "agent-start":
		info, err := agentInfo(fields["info"])
		if err != nil {
			return WorkflowProgress{}, err
		}
		return WorkflowProgress{Type: "agent-start", Info: &info}, nil
	case "agent-end":
		end, err := objectValue(fields["info"])
		if err != nil {
			return WorkflowProgress{}, err
		}
		info, err := agentInfo(fields["info"])
		if err != nil {
			return WorkflowProgress{}, err
		}
		outcome, _ := end["outcome"].(string)
		switch outcome {
		case workflow.AgentCompleted, workflow.AgentFailed, workflow.AgentCancelled:
		default:
			return WorkflowProgress{}, errors.New("invalid workflow agent outcome")
		}
		return WorkflowProgress{Type: "agent-end",
			End: &workflow.WorkflowAgentEndInfo{WorkflowAgentInfo: info, Outcome: outcome}}, nil
	default:
		return WorkflowProgress{}, errors.New("invalid workflow progress event")
	}
}

// agentInfo validates one agent identity.
func agentInfo(value any) (workflow.WorkflowAgentInfo, error) {
	fields, err := objectValue(value)
	if err != nil {
		return workflow.WorkflowAgentInfo{}, err
	}
	seq, ok := safeInteger(fields["seq"])
	if !ok || seq < 1 {
		return workflow.WorkflowAgentInfo{}, errors.New("workflow agent sequence must be a positive integer")
	}
	label, err := textValue(fields["label"], "agent label")
	if err != nil {
		return workflow.WorkflowAgentInfo{}, err
	}
	childID, err := textValue(fields["childId"], "child id")
	if err != nil {
		return workflow.WorkflowAgentInfo{}, err
	}
	info := workflow.WorkflowAgentInfo{Seq: seq, Label: label, ChildID: session.SessionID(childID)}
	if raw, present := fields["phase"]; present {
		if info.Phase, err = textValue(raw, "agent phase"); err != nil {
			return workflow.WorkflowAgentInfo{}, err
		}
	}
	return info, nil
}

// objectValue requires one JSON object.
func objectValue(value any) (map[string]any, error) {
	fields, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("workflow binding requires an object")
	}
	return fields, nil
}

// textValue requires one string member.
func textValue(value any, name string) (string, error) {
	text, ok := value.(string)
	if !ok {
		return "", errors.New("workflow " + name + " must be a string")
	}
	return text, nil
}

// safeInteger reads one integral JSON number.
func safeInteger(value any) (int, bool) {
	number, ok := value.(float64)
	if !ok || !isFinite(number) || number != float64(int(number)) {
		return 0, false
	}
	return int(number), true
}

// jsonString quotes one string as JSON.
func jsonString(value string) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return `""`
	}
	return string(encoded)
}
