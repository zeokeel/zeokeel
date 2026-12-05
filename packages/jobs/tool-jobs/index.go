// Port of DSH packages/jobs/tool-jobs/src/index.ts.
//
// Model-facing `job_output`, `job_list`, and `job_kill` tools over
// `ctx.jobs`. Loading the plugin attaches the controller required by
// producers. It also delivers completions the model has not already
// collected to the owning agent: injected into a busy owner's next step, or
// opening a turn on an idle one under the default `wakeup` delivery,
// unbounded unless `maxConsecutiveWakes` caps it per owner. A notice carries
// the job's output and result when it fits `inlineOutputBytes`, and
// `job_output` withdraws a notice still pending.

package tooljobs

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	outputretention "github.com/zeokeel/zeokeel/packages/util/output-retention"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "tool-jobs"

// Inject is DSH `inject = ['tools', 'jobs', 'systemPrompt']`.
var Inject = []string{tools.ServiceName, jobs.ServiceName, systemprompt.ServiceName}

// SourceKind is the `tool-jobs` MessageSource kind of completion notices.
const SourceKind = "tool-jobs"

// CompletionDelivery is how an uncollected completion reaches an owner that
// is already idle: `wakeup` opens a turn for it, `quiet` leaves it pending
// until something else wakes the owner. A busy owner is injected either way.
type CompletionDelivery = string

// Completion deliveries.
const (
	DeliveryQuiet  CompletionDelivery = "quiet"
	DeliveryWakeup CompletionDelivery = "wakeup"
)

// Config configures bounded `job_output` waits and completion-notice
// delivery. Nil fields take the built-in defaults (apply's `??` fallbacks).
type Config struct {
	// WaitTimeoutMs is the wait applied when `job_output` sets `wait`
	// without `timeout_ms` (default 30s).
	WaitTimeoutMs *float64 `json:"waitTimeoutMs,omitempty"`
	// MaxWaitTimeoutMs is the hard cap on any single wait; a larger
	// model-supplied `timeout_ms` is clamped down to it (default 10min).
	MaxWaitTimeoutMs *float64 `json:"maxWaitTimeoutMs,omitempty"`
	// CompletionDelivery says whether a completion opens a turn on an idle
	// owner (default `wakeup`).
	CompletionDelivery *CompletionDelivery `json:"completionDelivery,omitempty"`
	// MaxConsecutiveWakes is the turns one owner may have opened by
	// completion wakes before the next notice degrades to injection, reset by
	// any user-authored input. Absent by default: every idle completion wakes
	// its owner.
	MaxConsecutiveWakes *float64 `json:"maxConsecutiveWakes,omitempty"`
	// InlineOutputBytes is the largest complete completion notice, in UTF-8
	// bytes, that carries the job's output and final result inline (default
	// 2048); 0 never inlines.
	InlineOutputBytes *float64 `json:"inlineOutputBytes,omitempty"`
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("waitTimeoutMs", schemastery.Number().Min(1).Default(30_000)),
	schemastery.Field("maxWaitTimeoutMs", schemastery.Number().Min(1).Default(600_000)),
	schemastery.Field("completionDelivery", schemastery.Union(DeliveryQuiet, DeliveryWakeup).Default(DeliveryWakeup)),
	schemastery.Field("maxConsecutiveWakes", schemastery.Number().Min(1)),
	schemastery.Field("inlineOutputBytes", schemastery.Natural().Default(2048)),
)

// publicJobSchema is the shared schema for job-control outputs.
func publicJobSchema(required bool) tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{
		Type:                 "object",
		AdditionalProperties: tools.Bool(false),
		Required:             required,
		Properties: tools.ParameterSchemaSpec{
			tools.Prop("id", tools.ValueSchemaSpec{Type: "string", Required: true}),
			tools.Prop("kind", tools.ValueSchemaSpec{Type: "string", Required: true}),
			tools.Prop("label", tools.ValueSchemaSpec{Type: "string", Required: true}),
			tools.Prop("status", tools.ValueSchemaSpec{Type: "string", Required: true, Enum: []any{"running", "stopping", "completed", "killed", "failed"}}),
			tools.Prop("detail", tools.ValueSchemaSpec{Type: "string"}),
			tools.Prop("startedAt", tools.ValueSchemaSpec{Type: "integer", Required: true}),
			tools.Prop("finishedAt", tools.ValueSchemaSpec{Type: "integer"}),
		},
	}
}

func byteLength(s string) int { return len(s) }

func retain(kind outputretention.TextRetentionKind, text string, maxBytes int) string {
	retainer, err := outputretention.NewTextRetainer(outputretention.TextRetentionStrategy{Kind: kind, MaxBytes: maxBytes})
	if err != nil {
		return ""
	}
	retainer.PushString(text)
	return retainer.Finish().Text
}

func retainTail(text string, maxBytes int) string {
	return retain(outputretention.TextTail, text, maxBytes)
}
func retainHead(text string, maxBytes int) string {
	return retain(outputretention.TextHead, text, maxBytes)
}

// jsTrimStart is String.prototype.trimStart.
func jsTrimStart(s string) string {
	return strings.TrimLeftFunc(s, func(r rune) bool { return unicode.IsSpace(r) || r == 0xFEFF })
}

func fitWithSuffix(content, suffix string, maxBytes *int64, omitted string) string {
	complete := content + suffix
	if maxBytes == nil || int64(byteLength(complete)) <= *maxBytes {
		return complete
	}
	max := int(*maxBytes)
	prefix := omitted
	if strings.HasSuffix(content, jsTrimStart(omitted)) {
		prefix = ""
	}
	fixed := prefix + suffix
	fixedBytes := byteLength(fixed)
	if fixedBytes >= max {
		return retainTail(fixed, max)
	}
	return retainTail(content, max-fixedBytes) + fixed
}

// completionSummary is the one-line account of a settled job for the
// `notice` form's collapsed row.
func completionSummary(job jobs.JobView) string {
	return llm.BoundContextSummary(job.Kind + " " + job.Label + " " + PublicJob(job).statusLine())
}

// noticeDetail names the job's label as a notice does: the first non-empty
// line, bounded like a notice summary.
func noticeDetail(job jobs.JobView) string {
	text := jsTrimStart(job.Label)
	label := text
	if newline := strings.IndexByte(text, '\n'); newline != -1 {
		label = text[:newline] + "…"
	}
	return " (" + job.Kind + ": " + llm.BoundContextSummary(label) + ") finished " + PublicJob(job).statusLine()
}

// inlineCompletionNotice is the notice that carries the job's output and
// final result, when the complete text fits both maxBytes and the
// producer's cap ("" when it does not fit).
func inlineCompletionNotice(job jobs.JobView, output string, maxBytes int) (string, bool) {
	head := "background job " + string(job.ID) + noticeDetail(job)
	text := head + ". No new output."
	if output != "" {
		text = head + ". Output:\n" + strings.TrimSuffix(output, "\n")
	}
	bytes := byteLength(text)
	if bytes <= maxBytes && (job.OutputLimitBytes == nil || int64(bytes) <= *job.OutputLimitBytes) {
		return text, true
	}
	return "", false
}

func fitCompletionNotice(job jobs.JobView) string {
	prefix := "background job " + string(job.ID)
	detail := noticeDetail(job)
	action := "\nDone; job_output."
	complete := prefix + detail + ". Read its output with job_output."
	if job.OutputLimitBytes == nil || int64(byteLength(complete)) <= *job.OutputLimitBytes {
		return complete
	}
	maxBytes := int(*job.OutputLimitBytes)
	omitted := "\n[notice truncated]"
	fixed := prefix + omitted + action
	fixedBytes := byteLength(fixed)
	if fixedBytes <= maxBytes {
		if fixedBytes == maxBytes {
			return fixed
		}
		return prefix + retainHead(detail, maxBytes-fixedBytes) + omitted + action
	}
	compact := prefix + action
	if byteLength(compact) <= maxBytes {
		return compact
	}
	// A partial UUID cannot identify the job. Point the model at the listing instead.
	recovery := "background job ended; use job_list for id."
	if byteLength(recovery) <= maxBytes {
		return recovery
	}
	return retainHead("job_list", maxBytes)
}

func rawSingleText(content []llm.ContentBlock) (string, bool) {
	if len(content) != 1 || content[0].Type != llm.BlockText {
		return "", false
	}
	return content[0].Text, true
}

func boundSingleText(content []llm.ContentBlock, maxBytes int64) []llm.ContentBlock {
	text, ok := rawSingleText(content)
	if !ok {
		return nil
	}
	return []llm.ContentBlock{llm.TextBlock(fitWithSuffix(text, "", &maxBytes, "\n[result truncated]"))}
}

// validateJobID validates the non-empty constraint that ParameterSchemaSpec
// cannot express.
func validateJobID(value string) (jobs.JobID, error) {
	if value == "" {
		quoted, _ := json.Marshal(value)
		return "", tools.NewToolArgsError([]string{fmt.Sprintf("invalid job_id: expected a non-empty string, got %s", quoted)})
	}
	return jobs.JobID(value), nil
}

// presentJobCall is the pending presentation shared by the three generic
// job controls.
func presentJobCall(title string, kind tools.ToolCallKind, rawInput *string) tools.ToolCallView {
	view := tools.GenericCallView{Title: title, Kind: kind}
	if rawInput != nil {
		view.RawInput = *rawInput
	}
	return view
}

// pendingNotice is a completion notice not yet logged.
type pendingNotice struct {
	owner     session.SessionID
	messageID llm.MessageID
	// inline reports whether the notice carries held; otherwise `job_output`
	// returns it.
	inline bool
	// held is the consuming read taken at settlement (nil when the read stayed
	// in the registry).
	held *string
}

// jobOutputValue is the canonical `job_output` value.
type jobOutputValue struct {
	Text string            `json:"text"`
	Job  PublicJobSnapshot `json:"job"`
}

// jobKillValue is the canonical `job_kill` value.
type jobKillValue struct {
	Outcome string            `json:"outcome"`
	Job     PublicJobSnapshot `json:"job"`
}

// readBody is the consuming read as the model sees it: the delta, then the
// result once, then the status line.
func readBody(read jobs.JobRead) jobOutputValue {
	delta := RenderModelDelta(read.Chunks, read.Lossy, read.Job.Output.SpillPaths)
	text := delta
	if read.Result != nil {
		separator := ""
		if delta != "" && !strings.HasSuffix(delta, "\n") {
			separator = "\n"
		}
		text = delta + separator + *read.Result
	}
	return jobOutputValue{Text: text, Job: PublicJob(read.Job)}
}

// abortError is the AbortError a wait raises when the caller cancelled it.
// It carries the ABORTED identity itself: DSH's pipeline classifies a thrown
// `AbortError` that way, and this package returns it outside the abort path
// the pipeline recognizes from the signal alone.
type abortError struct{}

func (abortError) Error() string     { return "wait aborted" }
func (abortError) ErrorName() string { return "AbortError" }

// ErrorCode implements the pipeline's HarnessError identity.
func (abortError) ErrorCode() string { return tools.ToolAborted }

// nameOf is the DSH error name of err, "" when it carries none.
func nameOf(err error) string {
	if named, ok := err.(interface{ ErrorName() string }); ok {
		return named.ErrorName()
	}
	return ""
}

// contextBinder is implemented by registries whose events and controllers
// are relative to the accessing context (jobs-local `Bind`).
type contextBinder interface {
	Bind(ctx cordis.Context) jobs.JobRegistry
}

// accessJobs is DSH `ctx.jobs`: the registry bound to ctx.
func accessJobs(ctx cordis.Context) (jobs.JobRegistry, bool) {
	registry, ok := cordis.Get(ctx, jobs.Key)
	if !ok || registry == nil {
		return nil, false
	}
	if binder, ok := registry.(contextBinder); ok {
		return binder.Bind(ctx), true
	}
	return registry, true
}

func callerOf(agent coreagent.Agent) *session.SessionID {
	if agent == nil {
		return nil
	}
	id := agent.ID()
	return &id
}

// plugin is one mount's state (DSH `apply` closure).
type plugin struct {
	ctx         cordis.Context
	jobs        jobs.JobRegistry
	waitDefault float64
	waitCap     float64
	delivery    CompletionDelivery
	wakeBudget  *int
	inlineBytes int

	mu sync.Mutex
	// spentWakes counts the turns this plugin opened on each owner since that
	// owner last consumed human input, keyed by the exact Agent.
	spentWakes map[coreagent.Agent]int
	// pending is each completion notice until the model receives its output.
	pending map[jobs.JobID]pendingNotice
	// outputLimits is the producer cap captured at pre-execute.
	outputLimits map[*tools.ToolExecution]int64
	// killedByModel is live jobs whose kill the model itself requested
	// through `job_kill`.
	killedByModel map[jobs.JobID]bool
	// killing is `job_kill` calls in flight; a settlement landing inside one
	// is held until the kill's outcome decides whether it was the model's own.
	killing map[jobs.JobID]*killClaim
	// releasedReads is waits ended on next-step input whose consuming read
	// has not committed yet.
	releasedReads map[jobs.JobID]*releasedClaim
	// suppressedSettlements is a settlement a released read is expected to
	// carry; delivered at once if that read never commits.
	suppressedSettlements map[jobs.JobID]jobs.JobEvent
}

type releasedClaim struct{ pending int }

type killClaim struct {
	pending int
	held    *jobs.JobEvent
}

func (p *plugin) agents() (*coreagent.AgentRegistry, bool) {
	registry, ok := cordis.Get(p.ctx, coreagent.Key)
	return registry, ok && registry != nil
}

// visibleOutputLimit is the producer's cap for the job a `job_output` or
// `job_kill` call names, when it is visible to the caller.
func (p *plugin) visibleOutputLimit(exec *tools.ToolExecution) *int64 {
	if exec.Name != "job_output" && exec.Name != "job_kill" {
		return nil
	}
	var args struct {
		JobID any `json:"job_id"`
	}
	if len(exec.Arguments) == 0 || json.Unmarshal(exec.Arguments, &args) != nil {
		return nil
	}
	id, ok := args.JobID.(string)
	if !ok || id == "" {
		return nil
	}
	for _, job := range p.jobs.List(callerOf(exec.Agent)) {
		if string(job.ID) == id {
			return job.OutputLimitBytes
		}
	}
	return nil
}

func (p *plugin) finalizeJobContent(exec *tools.ToolExecution, result *tools.ToolExecutionResult) []llm.ContentBlock {
	p.mu.Lock()
	captured, ok := p.outputLimits[exec]
	delete(p.outputLimits, exec)
	p.mu.Unlock()
	var maxBytes *int64
	if ok {
		maxBytes = &captured
	} else {
		maxBytes = p.visibleOutputLimit(exec)
	}
	if maxBytes == nil {
		return nil
	}
	if exec.Name == "job_output" && !result.IsError {
		// This definition owns and schema-validates the canonical value.
		// Preserve its output/status split only while policy left the default
		// rendering intact.
		var value jobOutputValue
		if json.Unmarshal(result.Value, &value) == nil {
			body := value.Text
			if body == "" {
				body = "(no new output)"
			}
			content := strings.TrimSuffix(body, "\n")
			suffix := "\n" + value.Job.statusLine()
			if text, ok := rawSingleText(result.Content); ok && text == content+suffix {
				return []llm.ContentBlock{llm.TextBlock(fitWithSuffix(content, suffix, maxBytes, "\n[output truncated]"))}
			}
		}
	}
	return boundSingleText(result.Content, *maxBytes)
}

// beginReleasedRead claims the read that follows a wait this execution ended
// on next-step input; the returned function releases the claim.
func (p *plugin) beginReleasedRead(id jobs.JobID) func() {
	p.mu.Lock()
	claim := p.releasedReads[id]
	if claim == nil {
		claim = &releasedClaim{}
		p.releasedReads[id] = claim
	}
	claim.pending++
	p.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			claim.pending--
			if claim.pending != 0 {
				p.mu.Unlock()
				return
			}
			if p.releasedReads[id] == claim {
				delete(p.releasedReads, id)
			}
			// Every released read committed: the result carried the settlement.
			event, ok := p.suppressedSettlements[id]
			delete(p.suppressedSettlements, id)
			p.mu.Unlock()
			if ok {
				p.deliverSettlement(event)
			}
		})
	}
}

// deliverSettlement delivers one settlement that no caller already
// collected. A busy owner is injected; an idle owner is woken under
// `wakeup` delivery (within the wake budget). A failure to deliver panics
// so the registry's listener containment reports it.
func (p *plugin) deliverSettlement(event jobs.JobEvent) {
	job := event.Job
	if event.Cause == jobs.CauseTeardown || job == nil || job.Owner == nil {
		return
	}
	// The destination is the agent registered for the owner session now.
	agents, ok := p.agents()
	if !ok {
		return
	}
	owner, ok := agents.Get(*job.Owner)
	if !ok {
		return
	}
	// A stream longer than the bound cannot fit, so the read stays in the
	// registry. A read whose result makes the notice too long is held for
	// `job_output`, whose result the tool pipeline bounds and spills.
	var held *string
	if p.inlineBytes > 0 && job.Output.Total <= int64(p.inlineBytes) {
		read, err := p.jobs.Read(job.ID, job.Owner)
		if err != nil {
			panic(err)
		}
		text := readBody(read).Text
		held = &text
	}
	inline, isInline := "", false
	if held != nil {
		inline, isInline = inlineCompletionNotice(*job, *held, p.inlineBytes)
	}
	text := inline
	if !isInline {
		text = fitCompletionNotice(*job)
	}
	source, _ := json.Marshal(struct {
		Kind    string `json:"kind"`
		Form    string `json:"form"`
		Summary string `json:"summary"`
	}{SourceKind, "notice", completionSummary(*job)})
	message := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{Kind: SourceKind, Raw: source})
	p.mu.Lock()
	p.pending[job.ID] = pendingNotice{owner: *job.Owner, messageID: message.ID, inline: isInline, held: held}
	wake := false
	if p.delivery == DeliveryWakeup && owner.Status() == coreagent.StatusIdle {
		if p.wakeBudget == nil {
			wake = true
		} else if spent := p.spentWakes[owner]; spent < *p.wakeBudget {
			p.spentWakes[owner] = spent + 1
			wake = true
		}
	}
	p.mu.Unlock()
	var err error
	if wake {
		err = owner.Followup(message)
	} else {
		err = owner.Inject(message)
	}
	if err != nil {
		panic(err)
	}
}

// onJobEvent is the `{ owners: 'scope' }` subscription.
func (p *plugin) onJobEvent(event jobs.JobEvent) {
	if event.Job == nil {
		return
	}
	id := event.Job.ID
	switch event.Type {
	case jobs.EventRemoved:
		p.mu.Lock()
		delete(p.killedByModel, id)
		delete(p.pending, id)
		p.mu.Unlock()
		return
	case jobs.EventSettled:
	default:
		return
	}
	p.mu.Lock()
	if claim := p.killing[id]; claim != nil {
		// A `job_kill` is in flight: its outcome decides (Go-only: DSH's
		// kill is synchronous, so it always records before settlement).
		held := event
		claim.held = &held
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	p.onSettled(event)
}

func (p *plugin) onSettled(event jobs.JobEvent) {
	id := event.Job.ID
	p.mu.Lock()
	// The model's own kill result and a live waiter's collection both deliver
	// this settlement; only a settlement no caller collected is held for a
	// released read that has not committed yet.
	killed := p.killedByModel[id]
	delete(p.killedByModel, id)
	if killed || event.Awaited {
		p.mu.Unlock()
		return
	}
	if p.releasedReads[id] != nil {
		p.suppressedSettlements[id] = event
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	p.deliverSettlement(event)
}

func (p *plugin) jobOutput(args jobOutputArgs, exec *tools.ToolExecution) (jobOutputValue, error) {
	id, err := validateJobID(args.JobID)
	if err != nil {
		return jobOutputValue{}, err
	}
	if args.TimeoutMs != nil && (math.IsNaN(*args.TimeoutMs) || math.IsInf(*args.TimeoutMs, 0) || *args.TimeoutMs <= 0) {
		quoted, _ := json.Marshal(*args.TimeoutMs)
		return jobOutputValue{}, tools.NewToolArgsError([]string{fmt.Sprintf("invalid timeout_ms: expected a positive number of milliseconds, got %s", quoted)})
	}
	agent := exec.Agent
	caller := callerOf(agent)
	signal := exec.Signal
	if signal == nil {
		signal = context.Background()
	}
	// A wait this execution ends on next-step input claims the read that
	// follows it: the claim stays open until that read commits, so a
	// settlement landing first is delivered by the result, not a notice.
	var claimMu sync.Mutex
	var endReleasedRead func()
	releasedBy := ""
	defer func() {
		claimMu.Lock()
		end := endReleasedRead
		claimMu.Unlock()
		if end != nil {
			end()
		}
	}()
	if args.Wait != nil && *args.Wait {
		input, abortInput := context.WithCancel(signal)
		defer abortInput()
		var inputAborted atomic.Bool
		// FIXME (DSH #5965): a user-sourced inbox insertion is treated as a
		// user steer; the decision belongs to the delivering operation.
		checkInput := func() {
			// Only a user-authored message releases the wait. Other
			// current-step inputs stay queued for the next step.
			if agent == nil {
				return
			}
			steered := false
			for _, message := range agent.Inbox().NextStep() {
				if message.Source.Kind == "user" {
					steered = true
					break
				}
			}
			if !steered {
				return
			}
			claimMu.Lock()
			if endReleasedRead == nil {
				endReleasedRead = p.beginReleasedRead(id)
				releasedBy = "user steered"
			}
			claimMu.Unlock()
			inputAborted.Store(true)
			abortInput()
		}
		// Subscribe before reading pending input; each parallel wait owns its
		// listener.
		var unsubscribe func()
		if agent != nil {
			disposer, err := coreagent.OnInboxInserted(p.ctx, func(payload coreagent.InboxInsertedPayload) error {
				if payload.Agent == agent {
					checkInput()
				}
				return nil
			})
			if err != nil {
				return jobOutputValue{}, err
			}
			unsubscribe = func() { disposer.Dispose() }
		}
		checkInput()
		timeout := p.waitDefault
		if args.TimeoutMs != nil {
			timeout = *args.TimeoutMs
		}
		_, err := p.jobs.Wait(input, id, math.Min(timeout, p.waitCap), caller)
		if unsubscribe != nil {
			unsubscribe()
		}
		if err != nil {
			// The registry reports every abort as a cancellation. A wait this
			// tool released with its own input controller ends the same way,
			// so the abort reason is read from the caller's own signal here.
			if !inputAborted.Load() {
				// DSH's pipeline classifies a thrown `AbortError` as ABORTED;
				// this package rethrows the registry's cancellation, so it
				// carries the classification itself.
				if nameOf(err) == "AbortError" {
					return jobOutputValue{}, abortError{}
				}
				return jobOutputValue{}, err
			}
			if signal.Err() != nil {
				return jobOutputValue{}, abortError{}
			}
		}
	}
	read, err := p.jobs.Read(id, caller)
	if err != nil {
		return jobOutputValue{}, err
	}
	body := readBody(read)
	claimMu.Lock()
	released := releasedBy
	claimMu.Unlock()
	p.mu.Lock()
	// This result carries any settlement the released wait suppressed.
	if released != "" {
		delete(p.suppressedSettlements, id)
	}
	notice, hasNotice := p.pending[id]
	delete(p.pending, id)
	p.mu.Unlock()
	if hasNotice {
		// This result covers everything the pending notice reports.
		if agents, ok := p.agents(); ok {
			if owner, ok := agents.Get(notice.owner); ok {
				if _, err := owner.Inbox().Remove(notice.messageID); err != nil {
					return jobOutputValue{}, err
				}
			}
		}
		if notice.held != nil {
			body.Text = *notice.held + body.Text
		}
	}
	// The result, not the schema, explains an interruption.
	if released != "" && (body.Job.Status == jobs.StatusRunning || body.Job.Status == jobs.StatusStopping) {
		if body.Job.Detail == nil {
			detail := released
			body.Job.Detail = &detail
		} else {
			detail := *body.Job.Detail + "; " + released
			body.Job.Detail = &detail
		}
	}
	return body, nil
}

func (p *plugin) jobKill(args jobKillArgs, exec *tools.ToolExecution) (jobKillValue, error) {
	id, err := validateJobID(args.JobID)
	if err != nil {
		return jobKillValue{}, err
	}
	caller := callerOf(exec.Agent)
	reason := ""
	if args.Reason != nil {
		reason = *args.Reason
	}
	p.mu.Lock()
	claim := p.killing[id]
	if claim == nil {
		claim = &killClaim{}
		p.killing[id] = claim
	}
	claim.pending++
	p.mu.Unlock()
	result, killErr := p.jobs.Kill(id, caller, reason)
	p.mu.Lock()
	requested := killErr == nil && result == jobs.KillRequested
	if requested {
		// The model's own kill is its delivery: the settlement notice would
		// only repeat what this tool result already said.
		if claim.held == nil {
			p.killedByModel[id] = true
		}
		claim.held = nil
	}
	claim.pending--
	var held *jobs.JobEvent
	if claim.pending == 0 {
		delete(p.killing, id)
		held = claim.held
	}
	p.mu.Unlock()
	if held != nil {
		p.onSettled(*held)
	}
	if killErr != nil {
		return jobKillValue{}, killErr
	}
	// A projection describes current state without consuming pending output.
	view, err := p.jobs.Get(id, caller)
	if err != nil {
		return jobKillValue{}, err
	}
	outcome := "cancellation-requested"
	if result == jobs.KillAlreadyFinished {
		outcome = "already-finished"
	}
	return jobKillValue{Outcome: outcome, Job: PublicJob(view)}, nil
}

type jobOutputArgs struct {
	JobID     string   `json:"job_id"`
	Wait      *bool    `json:"wait,omitempty"`
	TimeoutMs *float64 `json:"timeout_ms,omitempty"`
}

type jobKillArgs struct {
	JobID  string  `json:"job_id"`
	Reason *string `json:"reason,omitempty"`
}

const jobIDDescription = "Job id returned by the tool that started the background work."

// Apply mounts the tools, the completion-notice delivery, and the job
// controller on ctx over a (possibly bare) config.
func Apply(ctx cordis.Context, config Config) error {
	p := &plugin{
		ctx:                   ctx,
		waitDefault:           30_000,
		waitCap:               600_000,
		delivery:              DeliveryWakeup,
		inlineBytes:           2048,
		spentWakes:            map[coreagent.Agent]int{},
		pending:               map[jobs.JobID]pendingNotice{},
		outputLimits:          map[*tools.ToolExecution]int64{},
		killedByModel:         map[jobs.JobID]bool{},
		killing:               map[jobs.JobID]*killClaim{},
		releasedReads:         map[jobs.JobID]*releasedClaim{},
		suppressedSettlements: map[jobs.JobID]jobs.JobEvent{},
	}
	if config.WaitTimeoutMs != nil {
		p.waitDefault = *config.WaitTimeoutMs
	}
	if config.MaxWaitTimeoutMs != nil {
		p.waitCap = *config.MaxWaitTimeoutMs
	}
	if config.CompletionDelivery != nil {
		p.delivery = *config.CompletionDelivery
	}
	if config.InlineOutputBytes != nil {
		p.inlineBytes = int(*config.InlineOutputBytes)
	}
	if p.waitDefault > p.waitCap {
		return fmt.Errorf("tool-jobs: waitTimeoutMs (%s) exceeds maxWaitTimeoutMs (%s)", jsNumber(p.waitDefault), jsNumber(p.waitCap))
	}
	// A budget is a count of turns: a fraction never names a turn, and
	// `Infinity` would spell an "unbounded" that omitting the field already
	// means.
	if config.MaxConsecutiveWakes != nil {
		budget := *config.MaxConsecutiveWakes
		if math.IsNaN(budget) || math.IsInf(budget, 0) || budget != math.Trunc(budget) || math.Abs(budget) > 1<<53-1 {
			return fmt.Errorf("tool-jobs: maxConsecutiveWakes (%s) must be a whole number of turns", jsNumber(budget))
		}
		value := int(budget)
		p.wakeBudget = &value
	}
	registry, ok := accessJobs(ctx)
	if !ok {
		return fmt.Errorf("tool-jobs: jobs service is unavailable")
	}
	p.jobs = registry
	service, ok := cordis.Get(ctx, tools.Key)
	if !ok {
		return fmt.Errorf("tool-jobs: tools service is unavailable")
	}
	prompt, ok := cordis.Get(ctx, systemprompt.Key)
	if !ok {
		return fmt.Errorf("tool-jobs: systemPrompt service is unavailable")
	}

	if p.delivery == DeliveryWakeup && p.wakeBudget != nil {
		if _, err := coreagent.OnInboxClaimed(ctx, func(payload coreagent.InboxClaimedPayload) error {
			// Claiming is the point the human's input actually enters a step; a
			// notice this plugin itself queued must not refill the budget.
			if payload.Message.Source.Kind == "user" {
				p.mu.Lock()
				delete(p.spentWakes, payload.Agent)
				p.mu.Unlock()
			}
			return nil
		}); err != nil {
			return err
		}
	}
	if _, err := session.OnEvent(ctx, func(s *session.Session, event session.SessionEvent) {
		if event.Type != "user/message" {
			return
		}
		data, err := session.DecodeData[llm.Message](event)
		if err != nil || data.Source.Kind != SourceKind {
			return
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		for id, notice := range p.pending {
			if notice.messageID != data.ID || notice.owner != s.ID() {
				continue
			}
			// A logged notice keeps only a read it did not carry, for `job_output`.
			if notice.inline || notice.held == nil {
				delete(p.pending, id)
			}
		}
	}); err != nil {
		return err
	}

	if _, err := tools.OnPreExecuteWithOptions(ctx, cordis.EventOptions{Prepend: true}, func(c context.Context, exec *tools.ToolExecution, next func() (tools.PreToolDecision, error)) (tools.PreToolDecision, error) {
		if maxBytes := p.visibleOutputLimit(exec); maxBytes != nil {
			p.mu.Lock()
			p.outputLimits[exec] = *maxBytes
			p.mu.Unlock()
		}
		return next()
	}); err != nil {
		return err
	}

	// Producers may start work only while a controller is attached.
	registry.AttachController("tool-jobs")

	// Cross-call guidance follows the filesystem sections and precedes product sections.
	retirement := "The background-job tools are no longer available. Their guidance no longer applies."
	if _, err := prompt.Section(ctx, systemprompt.PromptSection{
		Name:       "tool:jobs",
		Order:      prompt.GetSectionOrder("TOOL_JOBS"),
		Text:       "Track every background job id you start. You are notified in-session when a job finishes — do not busy-poll or sleep on one; keep working on independent steps and do not duplicate a running job's work. Before giving a final answer, collect every still-relevant job with job_output (set wait: true only when you are genuinely blocked on it), and job_kill jobs that stopped mattering.",
		Retirement: &retirement,
	}); err != nil {
		return err
	}

	// The registry routes each settlement to the scope this plugin was
	// mounted under; this listener owns delivery, not the choice of whom to
	// deliver to.
	registry.Events().Subscribe(jobs.JobEventFilter{Owners: "scope"}, p.onJobEvent)

	outputDefinition, err := tools.DefineTool(tools.DefineToolOptions[jobOutputArgs, jobOutputValue]{
		Name:        "job_output",
		Description: "Read a background job: output since the previous read for stream jobs, or the result of a finished final-output job.",
		// A timed-out wait returns job state rather than a TOOL_TIMEOUT error,
		// so this tool owns its deadline instead of using TimeoutMs.
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("job_id", tools.ValueSchemaSpec{Type: "string", Required: true, Description: jobIDDescription}),
			tools.Prop("wait", tools.ValueSchemaSpec{Type: "boolean", Description: "Block until the job finishes or the timeout expires; a timed-out wait leaves the job running. Defaults to false."}),
			tools.Prop("timeout_ms", tools.ValueSchemaSpec{Type: "number", Description: "Max wait in milliseconds with wait: true. Defaults to and is capped by configuration."}),
		},
		FinalizeContent: p.finalizeJobContent,
		Output: tools.DefineToolOutput[jobOutputArgs, jobOutputValue]{
			Schema: tools.ValueSchemaSpec{
				Type:                 "object",
				AdditionalProperties: tools.Bool(false),
				Properties: tools.ParameterSchemaSpec{
					tools.Prop("text", tools.ValueSchemaSpec{Type: "string", Required: true}),
					tools.Prop("job", publicJobSchema(true)),
				},
			},
			Render: func(_ jobOutputArgs, value jobOutputValue) []llm.ContentBlock {
				body := value.Text
				if body == "" {
					body = "(no new output)"
				}
				separator := "\n"
				if strings.HasSuffix(body, "\n") {
					separator = ""
				}
				return []llm.ContentBlock{llm.TextBlock(body + separator + value.Job.statusLine())}
			},
		},
		Execute: p.jobOutput,
		PresentCall: func(args jobOutputArgs) tools.ToolCallView {
			id := args.JobID
			return presentJobCall("Read output from background job "+id, tools.KindRead, &id)
		},
	})
	if err != nil {
		return err
	}
	listDefinition, err := tools.DefineTool(tools.DefineToolOptions[struct{}, []PublicJobSnapshot]{
		Name:        "job_list",
		Description: "List your background jobs (running and finished) with their ids, kinds, and statuses.",
		Parameters:  tools.ParameterSchemaSpec{},
		// Listing reads a status snapshot and consumes no output cursor or
		// completion notice.
		IsConcurrencySafe: func(struct{}) bool { return true },
		Output: tools.DefineToolOutput[struct{}, []PublicJobSnapshot]{
			Schema: tools.ValueSchemaSpec{Type: "array", Items: func() *tools.ValueSchemaSpec { s := publicJobSchema(false); return &s }()},
			Render: func(_ struct{}, list []PublicJobSnapshot) []llm.ContentBlock {
				if len(list) == 0 {
					return []llm.ContentBlock{llm.TextBlock("(no background jobs)")}
				}
				lines := make([]string, len(list))
				for i, t := range list {
					lines[i] = fmt.Sprintf("%s [%s] %s — %s", t.ID, t.Kind, t.Status, t.Label)
				}
				return []llm.ContentBlock{llm.TextBlock(strings.Join(lines, "\n"))}
			},
		},
		Execute: func(_ struct{}, exec *tools.ToolExecution) ([]PublicJobSnapshot, error) {
			views := p.jobs.List(callerOf(exec.Agent))
			out := make([]PublicJobSnapshot, len(views))
			for i, view := range views {
				out[i] = PublicJob(view)
			}
			return out, nil
		},
		PresentCall: func(struct{}) tools.ToolCallView { return presentJobCall("List background jobs", tools.KindRead, nil) },
	})
	if err != nil {
		return err
	}
	killDefinition, err := tools.DefineTool(tools.DefineToolOptions[jobKillArgs, jobKillValue]{
		Name:        "job_kill",
		Description: "Request cancellation of a running background job.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("job_id", tools.ValueSchemaSpec{Type: "string", Required: true, Description: jobIDDescription}),
			tools.Prop("reason", tools.ValueSchemaSpec{Type: "string", Description: "Optional short reason, recorded in the log and forwarded to the job."}),
		},
		FinalizeContent: p.finalizeJobContent,
		Output: tools.DefineToolOutput[jobKillArgs, jobKillValue]{
			Schema: tools.ValueSchemaSpec{
				Type:                 "object",
				AdditionalProperties: tools.Bool(false),
				Properties: tools.ParameterSchemaSpec{
					tools.Prop("outcome", tools.ValueSchemaSpec{Type: "string", Required: true, Enum: []any{"cancellation-requested", "already-finished"}}),
					tools.Prop("job", publicJobSchema(true)),
				},
			},
			Render: func(_ jobKillArgs, value jobKillValue) []llm.ContentBlock {
				if value.Outcome == "already-finished" {
					return []llm.ContentBlock{llm.TextBlock("job " + value.Job.ID + " had already finished " + value.Job.statusLine())}
				}
				return []llm.ContentBlock{llm.TextBlock("requested cancellation of job " + value.Job.ID)}
			},
		},
		Execute: p.jobKill,
		PresentCall: func(args jobKillArgs) tools.ToolCallView {
			id := args.JobID
			return presentJobCall("Kill background job "+id, tools.KindExecute, &id)
		},
	})
	if err != nil {
		return err
	}
	for _, definition := range []*tools.ToolDefinition{outputDefinition, listDefinition, killDefinition} {
		if _, err := service.Register(ctx, definition); err != nil {
			return err
		}
	}
	return nil
}

// jsNumber renders a number as JavaScript's String(number) does for the
// values a config carries.
func jsNumber(value float64) string {
	if math.IsInf(value, 1) {
		return "Infinity"
	}
	if math.IsInf(value, -1) {
		return "-Infinity"
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return "NaN"
	}
	return string(encoded)
}

// Plugin is the Loader row `@deepseek-ai/dsh-tool-jobs`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.PluginInjector.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	validated, err := ConfigSchema.Validate(value)
	if err != nil {
		return err
	}
	var config Config
	if err := schemastery.Decode(validated, &config); err != nil {
		return err
	}
	return Apply(ctx, config)
}
