// Port of DSH packages/shell/tool-bash-persistent/src/index.ts.
//
// Model-facing persistent `bash` tool over the owner-scoped PTY seam.

package toolbashpersistent

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
	outputretention "github.com/zeokeel/zeokeel/packages/util/output-retention"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// TODO: Replace the file-search advice; arbitrary command output need not come from a searchable file.
const truncatedMessage = "<response clipped><NOTE>To save on context only part of this file has been shown to you. You should retry this tool after you have searched inside the file with `grep -n` in order to find the line numbers of what you are looking for.</NOTE>"
const lostPrefixMessage = "<response clipped><NOTE>The beginning of this command output was dropped by the terminal scrollback limit. The following text is the earliest retained output.</NOTE>\n"
const shellResetMessage = "The persistent bash shell was reset; the next bash call starts from the workspace with a fresh current directory and environment."

// Status trailer for a command that never reported an exit code; settled
// commands append `[Command finished with exit code N]` instead (see
// renderCaptured).
const timeoutStatusMarker = "[Command timed out or OOM]"

// TIMEOUT_CODE is the deadline code of one command.
const TIMEOUT_CODE = "PERSISTENT_BASH_TIMEOUT"

// One page is enough to find a just-emitted completion marker; the full
// scrollback is assembled only when a command settles or needs partial output.
const scrollbackPageLines = 1_000
const pollInterval = 25 * time.Millisecond

// DEFAULT_DESCRIPTION is the default model-facing tool description.
const DEFAULT_DESCRIPTION = "Run commands in a persistent bash shell. State, including the current directory and exported environment variables, persists across calls for this agent."

// Name is the Cordis plugin name.
const Name = "tool-bash-persistent"

// Config is the configuration for the persistent Bash tool.
type Config struct {
	// BackendType is the PTY backend used for each owner-isolated persistent
	// shell (default `shell`).
	BackendType string `json:"backendType"`
	// TimeoutMs is the wall-clock limit for one command (default 300000).
	TimeoutMs float64 `json:"timeoutMs"`
	// MaxOutputChars is the maximum returned command-output characters
	// before clipping (default 16000).
	MaxOutputChars float64 `json:"maxOutputChars"`
	// Description is the model-facing tool description.
	Description string `json:"description"`
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("backendType", schemastery.String().Default("shell")),
	schemastery.Field("timeoutMs", schemastery.Number().Default(300_000)),
	schemastery.Field("maxOutputChars", schemastery.Number().Default(16_000)),
	schemastery.Field("description", schemastery.String().Default(DEFAULT_DESCRIPTION)),
)

type resolvedConfig struct {
	backendType    string
	timeoutMs      float64
	maxOutputChars int
	description    string
}

const maxSafeInteger = 1<<53 - 1

func isSafeInteger(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value == math.Trunc(value) && math.Abs(value) <= maxSafeInteger
}

// resolveConfig applies DSH apply()'s fallbacks and validation.
func resolveConfig(config Config) (resolvedConfig, error) {
	// Schemastery has filled every default; an explicitly empty value stays empty.
	resolved := resolvedConfig{backendType: config.BackendType, description: config.Description}
	if strings.TrimSpace(resolved.backendType) == "" {
		return resolved, errors.New("tool-bash-persistent: backendType must be non-empty")
	}
	if !isSafeInteger(config.TimeoutMs) || config.TimeoutMs <= 0 {
		return resolved, errors.New("tool-bash-persistent: timeoutMs must be a positive safe integer")
	}
	resolved.timeoutMs = config.TimeoutMs
	if !isSafeInteger(config.MaxOutputChars) || config.MaxOutputChars <= 0 {
		return resolved, errors.New("tool-bash-persistent: maxOutputChars must be a positive safe integer")
	}
	resolved.maxOutputChars = int(math.Min(config.MaxOutputChars, math.MaxInt))
	if strings.TrimSpace(resolved.description) == "" {
		return resolved, errors.New("tool-bash-persistent: description must be non-empty")
	}
	return resolved, nil
}

type commandMarkers struct {
	start string
	end   string
}

type retainedOutput struct {
	text      string
	truncated bool
}

type capturedOutput struct {
	text       string
	incomplete bool
	exitCode   *int
}

// utf16Len is JS `string.length`.
func utf16Len(text string) int {
	n := 0
	for _, r := range text {
		n += utf16.RuneLen(r)
	}
	return n
}

func maybeTruncate(content string, maxOutputChars int, incomplete bool) string {
	length := utf16Len(content)
	if length <= maxOutputChars && !incomplete {
		return content
	}
	if length <= maxOutputChars {
		return content + truncatedMessage
	}
	return outputretention.TruncateWithoutSplittingSurrogatePair(content, maxOutputChars) + truncatedMessage
}

// randomUUID is node:crypto randomUUID (RFC 4122 v4).
func randomUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func markers() commandMarkers {
	nonce := randomUUID()
	return commandMarkers{
		start: "__DSH_PERSISTENT_BASH_START_" + nonce + "__",
		end:   "__DSH_PERSISTENT_BASH_END_" + nonce + ":",
	}
}

var bashQuoter = strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\r", `\r`, "\n", `\n`)

func quoteForBash(value string) string {
	return "$'" + bashQuoter.Replace(value) + "'"
}

func wrapCommand(command string, marker commandMarkers) string {
	// Keep the wrapper on one physical line. An interactive bash prints PS2 for
	// embedded newlines before executing the buffer, which would leak terminal
	// prompts and marker source text into the model-facing result.
	return `printf '%s\n' ` + quoteForBash(marker.start) + `; eval -- ` + quoteForBash(command) +
		`; __dsh_persistent_bash_status=$?; printf '%s%s\n' ` + quoteForBash(marker.end) + ` "$__dsh_persistent_bash_status"`
}

var trailingNewlines = regexp.MustCompile(`(?:\r?\n)+$`)

func trimTrailingNewline(text string) string { return trailingNewlines.ReplaceAllString(text, "") }

// trimLeadingNewline drops one leading \r?\n (DSH: a single-newline replace).
func trimLeadingNewline(text string) string {
	if strings.HasPrefix(text, "\r\n") {
		return text[2:]
	}
	return strings.TrimPrefix(text, "\n")
}

var statusDigits = regexp.MustCompile(`^(\d+)\r?\n`)

// lastIndexFrom is JS `text.lastIndexOf(search, fromIndex)`.
func lastIndexFrom(text, search string, fromIndex int) int {
	if fromIndex < 0 {
		fromIndex = 0
	}
	limit := min(fromIndex+len(search), len(text))
	return strings.LastIndex(text[:limit], search)
}

// sliceFrom is JS `text.slice(start)` for start ≥ -1 offsets used here.
func sliceFrom(text string, start int) string {
	if start < 0 {
		start = max(len(text)+start, 0)
	}
	if start > len(text) {
		return ""
	}
	return text[start:]
}

func commandOutput(snapshot retainedOutput, marker commandMarkers) *capturedOutput {
	text := snapshot.text
	end := strings.LastIndex(text, marker.end)
	match := statusDigits.FindStringSubmatch(sliceFrom(text, end+len(marker.end)))
	if match == nil {
		return nil
	}
	exitCode, err := strconv.Atoi(match[1])
	if err != nil {
		return nil
	}
	startMarker := lastIndexFrom(text, marker.start, end)
	start := 0
	if startMarker >= 0 {
		start = startMarker + len(marker.start)
	}
	body := ""
	if end >= start {
		body = text[start:end]
	}
	return &capturedOutput{
		text:       trimTrailingNewline(trimLeadingNewline(body)),
		incomplete: startMarker < 0,
		exitCode:   &exitCode,
	}
}

func partialOutput(snapshot retainedOutput, marker commandMarkers, fallback string, fallbackTruncated bool) capturedOutput {
	if startMarker := strings.LastIndex(snapshot.text, marker.start); startMarker >= 0 {
		return capturedOutput{text: trimTrailingNewline(trimLeadingNewline(snapshot.text[startMarker+len(marker.start):]))}
	}
	fallbackStart := strings.LastIndex(fallback, marker.start)
	afterStart := fallback
	if fallbackStart >= 0 {
		afterStart = trimLeadingNewline(fallback[fallbackStart+len(marker.start):])
	}
	beforeEnd := afterStart
	if fallbackEnd := strings.LastIndex(afterStart, marker.end); fallbackEnd >= 0 {
		beforeEnd = afterStart[:fallbackEnd]
	}
	return capturedOutput{text: trimTrailingNewline(beforeEnd), incomplete: fallbackTruncated || fallbackStart < 0}
}

func nextScrollbackOffset(page terminal.TerminalReadResult, offset int) (int, bool) {
	if page.Text == "" || page.LineEnd <= offset {
		return 0, false
	}
	return page.LineEnd, true
}

func renderCaptured(output capturedOutput, maxOutputChars int) string {
	rendered := maybeTruncate(output.text, maxOutputChars, output.incomplete)
	withPrefix := rendered
	if output.incomplete && output.text != "" {
		withPrefix = lostPrefixMessage + rendered
	}
	marker := ""
	if output.exitCode != nil {
		marker = fmt.Sprintf("[Command finished with exit code %d]", *output.exitCode)
	}
	return appendStatusMarker(withPrefix, marker)
}

func appendStatusMarker(content, marker string) string {
	if marker == "" {
		return content
	}
	if content == "" {
		return marker
	}
	return content + "\n" + marker
}

func renderShellExitStatus(content string, status terminal.TerminalSessionStatus) string {
	var marker string
	switch {
	case status.Signal != nil:
		marker = "[shell killed by signal: " + *status.Signal + "]"
	case status.ExitCode != nil:
		marker = fmt.Sprintf("[shell exited: code %d]", *status.ExitCode)
	default:
		marker = "[shell exited]"
	}
	return appendStatusMarker(content, marker)
}

// terminalsAPI is the subset of `ctx.terminals` the tool uses (a seam so
// package tests can inject failures, as DSH spies on the service).
type terminalsAPI interface {
	Spawn(owner coreagent.Agent, request terminal.TerminalSpawnRequest, signal context.Context) (terminal.TerminalSpawnResult, error)
	StartSend(owner coreagent.Agent, id terminal.TerminalSessionID, request terminal.TerminalSendRequest) (terminal.TerminalSendOperation, error)
	Read(owner coreagent.Agent, id terminal.TerminalSessionID, request terminal.TerminalReadRequest) (terminal.TerminalReadResult, error)
	Kill(owner coreagent.Agent, id terminal.TerminalSessionID, reason string) (bool, error)
	List(owner coreagent.Agent) []terminal.TerminalSessionSnapshot
}

func readPage(terminals terminalsAPI, owner coreagent.Agent, id terminal.TerminalSessionID, offset int) (terminal.TerminalReadResult, error) {
	count := scrollbackPageLines
	return terminals.Read(owner, id, terminal.TerminalReadRequest{Offset: &offset, Count: &count})
}

func retainedScrollback(terminals terminalsAPI, owner coreagent.Agent, id terminal.TerminalSessionID, latest *terminal.TerminalReadResult) (retainedOutput, error) {
	if latest == nil {
		page, err := readPage(terminals, owner, id, 0)
		if err != nil {
			return retainedOutput{}, err
		}
		latest = &page
	}
	var pages []string
	if latest.Text != "" {
		pages = append(pages, latest.Text)
	}
	offset := latest.LineEnd
	truncated := latest.Truncated
	for offset < latest.TotalLines {
		page, err := readPage(terminals, owner, id, offset)
		if err != nil {
			return retainedOutput{}, err
		}
		truncated = truncated || page.Truncated
		if page.Text != "" {
			pages = append([]string{page.Text}, pages...)
		}
		next, ok := nextScrollbackOffset(page, offset)
		if !ok || next >= page.TotalLines {
			break
		}
		offset = next
	}
	return retainedOutput{text: strings.Join(pages, "\n"), truncated: truncated}, nil
}

// shellEntry is one owner's (possibly pending) shell creation: DSH's cached
// Promise<TerminalSessionId>.
type shellEntry struct {
	done chan struct{}
	id   terminal.TerminalSessionID
	err  error
}

// persistentShells is the owner-scoped shell registry.
type persistentShells struct {
	ctx       cordis.Context
	config    resolvedConfig
	terminals terminalsAPI

	mu               sync.Mutex
	pending          map[coreagent.Agent]*shellEntry
	live             map[coreagent.Agent]terminal.TerminalSessionID
	creating         sync.WaitGroup
	cleanupInstalled map[coreagent.Agent]bool
	lifecycle        context.Context
	abortLifecycle   context.CancelCauseFunc
}

func newPersistentShells(ctx cordis.Context, config resolvedConfig, terminals terminalsAPI) (*persistentShells, error) {
	lifecycle, abort := context.WithCancelCause(context.Background())
	shells := &persistentShells{
		ctx: ctx, config: config, terminals: terminals,
		pending:          map[coreagent.Agent]*shellEntry{},
		live:             map[coreagent.Agent]terminal.TerminalSessionID{},
		cleanupInstalled: map[coreagent.Agent]bool{},
		lifecycle:        lifecycle, abortLifecycle: abort,
	}
	_, err := ctx.EffectLabeled("tool-bash-persistent shell cleanup", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(shells.dispose)}
	})
	if err != nil {
		abort(err)
		return nil, err
	}
	return shells, nil
}

func (s *persistentShells) dispose() {
	s.abortLifecycle(errors.New("tool-bash-persistent disposed during shell creation"))
	s.creating.Wait()
	s.mu.Lock()
	live := make(map[coreagent.Agent]terminal.TerminalSessionID, len(s.live))
	for owner, id := range s.live {
		live[owner] = id
	}
	s.mu.Unlock()
	var wg sync.WaitGroup
	var failures []error
	var failuresMu sync.Mutex
	for owner, id := range live {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.close(owner, id, "tool-bash-persistent disposed"); err != nil {
				failuresMu.Lock()
				failures = append(failures, err)
				failuresMu.Unlock()
			}
		}()
	}
	wg.Wait()
	s.mu.Lock()
	clear(s.live)
	s.mu.Unlock()
	if err := errors.Join(failures...); err != nil {
		// DSH rejects the effect cleanup; Go cleanups cannot fail.
		s.ctx.Logger().Error("tool-bash-persistent shell cleanup failed: "+err.Error(), nil)
	}
}

func (s *persistentShells) close(owner coreagent.Agent, id terminal.TerminalSessionID, reason string) error {
	found := false
	for _, snapshot := range s.terminals.List(owner) {
		if snapshot.SessionID == id {
			found = true
			break
		}
	}
	if !found {
		return nil
	}
	_, err := s.terminals.Kill(owner, id, reason)
	return err
}

func (s *persistentShells) reset(owner coreagent.Agent, reason string) error {
	s.mu.Lock()
	delete(s.pending, owner)
	id, ok := s.live[owner]
	delete(s.live, owner)
	s.mu.Unlock()
	if ok {
		return s.close(owner, id, reason)
	}
	return nil
}

// anySignal is AbortSignal.any([caller, lifecycle]): cancellation of
// caller propagates synchronously (a child context keeps its cause), the
// plugin lifecycle through an AfterFunc.
func anySignal(caller, lifecycle context.Context) (context.Context, func()) {
	combined, cancel := context.WithCancelCause(caller)
	if err := context.Cause(lifecycle); err != nil {
		cancel(err)
	}
	stop := context.AfterFunc(lifecycle, func() { cancel(context.Cause(lifecycle)) })
	return combined, func() {
		stop()
		cancel(context.Canceled)
	}
}

func (s *persistentShells) get(owner coreagent.Agent, signal context.Context) (terminal.TerminalSessionID, error) {
	s.mu.Lock()
	if existing := s.pending[owner]; existing != nil {
		s.mu.Unlock()
		<-existing.done
		return existing.id, existing.err
	}
	entry := &shellEntry{done: make(chan struct{})}
	s.pending[owner] = entry
	s.creating.Add(1)
	s.mu.Unlock()
	defer s.creating.Done()
	entry.id, entry.err = s.create(owner, signal)
	close(entry.done)
	return entry.id, entry.err
}

func (s *persistentShells) create(owner coreagent.Agent, signal context.Context) (terminal.TerminalSessionID, error) {
	combined, release := anySignal(signal, s.lifecycle)
	defer release()
	id, err := s.spawnAndInitialize(owner, combined)
	if err != nil {
		if resetErr := s.reset(owner, "persistent bash initialization failed"); resetErr != nil {
			return "", resetErr
		}
		return "", err
	}
	return id, nil
}

func (s *persistentShells) spawnAndInitialize(owner coreagent.Agent, signal context.Context) (terminal.TerminalSessionID, error) {
	directories, ok := cordis.Get(s.ctx, workingdirectory.Key)
	if !ok || directories == nil {
		return "", errors.New("tool-bash-persistent: workingDirectory service unavailable")
	}
	cwd, err := directories.Ensure(signal, owner)
	if err != nil {
		return "", err
	}
	spawned, err := s.terminals.Spawn(owner, terminal.TerminalSpawnRequest{Type: s.config.backendType, Cwd: &cwd}, signal)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.live[owner] = spawned.SessionID
	install := !s.cleanupInstalled[owner]
	s.cleanupInstalled[owner] = true
	s.mu.Unlock()
	if install {
		_, _ = owner.Ctx().EffectLabeled("tool-bash-persistent owner cache cleanup", func() cordis.Effect {
			return cordis.Effect{cordis.CleanupOf(func() {
				s.mu.Lock()
				delete(s.pending, owner)
				delete(s.live, owner)
				delete(s.cleanupInstalled, owner)
				s.mu.Unlock()
			})}
		})
	}
	// Suppress input echo and history expansion, which would otherwise
	// rewrite `!` sequences or discard the whole wrapper line before bash
	// parses it. The prompt stays the backend's own, so the backend's
	// prompt-based readiness detection keeps working.
	setup, err := s.terminals.StartSend(owner, spawned.SessionID, terminal.TerminalSendRequest{Text: "stty -echo; set +H", Submit: true, Signal: signal})
	if err != nil {
		return "", err
	}
	result, err := setup.Done()
	if err != nil {
		return "", err
	}
	if result.SessionStatus.Kind == "exited" || result.WaitReason == terminal.WaitTimeout {
		return "", terminal.NewTerminalError("persistent bash shell did not accept initialization", terminal.INIT_REJECTED, nil)
	}
	return spawned.SessionID, nil
}

func (s *persistentShells) status(owner coreagent.Agent, id terminal.TerminalSessionID) *terminal.TerminalSessionStatus {
	for _, snapshot := range s.terminals.List(owner) {
		if snapshot.SessionID == id {
			status := snapshot.Status
			return &status
		}
	}
	return nil
}

// respondToSessionExit renders the exited-session result, resets the owner's
// shell, and appends the reset message that tells the model the next call
// starts fresh.
func (s *persistentShells) respondToSessionExit(owner coreagent.Agent, id terminal.TerminalSessionID, status terminal.TerminalSessionStatus, marker commandMarkers, fallback string, fallbackTruncated bool) (string, error) {
	snapshot, err := retainedScrollback(s.terminals, owner, id, nil)
	if err != nil {
		return "", err
	}
	if err := s.reset(owner, "persistent bash shell exited"); err != nil {
		return "", err
	}
	parts := []string{}
	for _, part := range []string{
		renderShellExitStatus(renderCaptured(partialOutput(snapshot, marker, fallback, fallbackTruncated), s.config.maxOutputChars), status),
		shellResetMessage,
	} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "\n"), nil
}

// jsRound is JS Math.round.
func jsRound(value float64) float64 { return math.Floor(value + 0.5) }

func (s *persistentShells) executeCommand(owner coreagent.Agent, command string, upstream context.Context) (string, error) {
	commandDeadline, err := timeout.NewDeadline(upstream, s.config.timeoutMs, TIMEOUT_CODE)
	if err != nil {
		return "", err
	}
	defer commandDeadline.Dispose()
	signal := commandDeadline.Signal
	id, err := s.get(owner, signal)
	if err != nil {
		// Initialization owns rollback; only this caller's cancellation becomes ABORTED.
		if cause := context.Cause(upstream); cause != nil && (err == cause || errors.Is(err, cause)) {
			return "", nil
		}
		return "", err
	}
	marker := markers()
	wrapped := wrapCommand(command, marker)
	first := true
	fallback := ""
	fallbackTruncated := false

	for {
		// The shell may flip to exited between iterations (a fast `exit` can
		// settle the previous send while its exit event is still in flight);
		// re-observing status before the next send closes that gap.
		if status := s.status(owner, id); status != nil && status.Kind == "exited" {
			return s.respondToSessionExit(owner, id, *status, marker, fallback, fallbackTruncated)
		}
		text := ""
		if first {
			text = wrapped
		}
		operation, err := s.terminals.StartSend(owner, id, terminal.TerminalSendRequest{Text: text, Submit: first, Signal: signal})
		var result terminal.TerminalSendResult
		if err == nil {
			first = false
			result, err = operation.Done()
		}
		if err != nil {
			if resetErr := s.reset(owner, "persistent bash send failed"); resetErr != nil {
				return "", resetErr
			}
			return "", err
		}
		incremental := operation.ReadOutput()
		if incremental.Delta != "" {
			fallback += incremental.Delta
		} else {
			fallback = result.Viewport
		}
		fallbackTruncated = fallbackTruncated || incremental.Truncated || result.Truncated
		latest, err := readPage(s.terminals, owner, id, 0)
		if err != nil {
			return "", err
		}
		if timedOut := timeout.TimeoutOf(signal, TIMEOUT_CODE); timedOut != nil {
			snapshot, err := retainedScrollback(s.terminals, owner, id, &latest)
			if err != nil {
				return "", err
			}
			partial := renderCaptured(partialOutput(snapshot, marker, fallback, fallbackTruncated), s.config.maxOutputChars)
			if err := s.reset(owner, "persistent bash command timed out"); err != nil {
				return "", err
			}
			return strings.Join([]string{
				// TODO: Report a timeout only; this signal does not establish an OOM.
				fmt.Sprintf("Your command timed out after %s seconds or experienced an OOM error. Below is partial output:", strconv.FormatFloat(jsRound(timedOut.TimeoutMs/1000), 'f', -1, 64)),
				appendStatusMarker(partial, timeoutStatusMarker),
				shellResetMessage,
			}, "\n"), nil
		}
		if signal.Err() != nil {
			if err := s.reset(owner, "persistent bash command aborted"); err != nil {
				return "", err
			}
			// ToolRuntime publishes ABORTED after this cancelled invocation settles.
			return "", nil
		}
		if strings.Contains(latest.Text, marker.end) {
			snapshot, err := retainedScrollback(s.terminals, owner, id, &latest)
			if err != nil {
				return "", err
			}
			if complete := commandOutput(snapshot, marker); complete != nil {
				return renderCaptured(*complete, s.config.maxOutputChars), nil
			}
		}
		if result.SessionStatus.Kind == "exited" {
			return s.respondToSessionExit(owner, id, result.SessionStatus, marker, fallback, fallbackTruncated)
		}
		// The shell reads stdin again (its prompt, or a foreground child's own
		// read) without having printed the end marker — e.g. `exec`, an
		// interrupt, or an interactive child. Return what was captured instead
		// of spinning until the command deadline.
		if result.WaitReason == terminal.WaitStdinRead {
			snapshot, err := retainedScrollback(s.terminals, owner, id, &latest)
			if err != nil {
				return "", err
			}
			return renderCaptured(partialOutput(snapshot, marker, fallback, fallbackTruncated), s.config.maxOutputChars), nil
		}
		time.Sleep(pollInterval)
	}
}

// ownerQueue serializes calls per owner (DSH's WeakMap of promise tails).
type ownerQueue struct {
	mu    sync.Mutex
	tails map[coreagent.Agent]chan struct{}
}

func (q *ownerQueue) serialized(owner coreagent.Agent, operation func() (string, error)) (string, error) {
	q.mu.Lock()
	prior := q.tails[owner]
	tail := make(chan struct{})
	q.tails[owner] = tail
	q.mu.Unlock()
	defer func() {
		close(tail)
		q.mu.Lock()
		if q.tails[owner] == tail {
			delete(q.tails, owner)
		}
		q.mu.Unlock()
	}()
	if prior != nil {
		<-prior
	}
	return operation()
}

type bashArgs struct {
	Command string `json:"command"`
}

// registerPersistentBash registers the model-facing persistent `bash` tool.
func registerPersistentBash(ctx cordis.Context, config resolvedConfig, terminals terminalsAPI) error {
	shells, err := newPersistentShells(ctx, config, terminals)
	if err != nil {
		return err
	}
	queues := &ownerQueue{tails: map[coreagent.Agent]chan struct{}{}}
	definition, err := tools.DefineTool(tools.DefineToolOptions[bashArgs, string]{
		Name:        "bash",
		Description: config.description,
		Parameters: tools.ParameterSchemaSpec{tools.Prop("command", tools.ValueSchemaSpec{
			Type:        "string",
			Required:    true,
			Description: "The bash command to run. Relative path is preferred in the command.",
		})},
		Output: tools.DefineToolOutput[bashArgs, string]{
			Schema: tools.ValueSchemaSpec{Type: "string"},
			Render: func(_ bashArgs, value string) []llm.ContentBlock { return []llm.ContentBlock{llm.TextBlock(value)} },
		},
		Execute: func(args bashArgs, exec *tools.ToolExecution) (string, error) {
			if strings.TrimSpace(args.Command) == "" {
				return "", tools.NewToolArgsError([]string{"command must be a non-empty string"})
			}
			owner := exec.Agent
			if owner == nil {
				return "", tools.NewToolContextUnavailableError("bash requires an owning agent session", nil)
			}
			return queues.serialized(owner, func() (string, error) {
				if exec.Signal.Err() != nil {
					return "", nil // ToolRuntime publishes ABORTED after settlement.
				}
				return shells.executeCommand(owner, args.Command, exec.Signal)
			})
		},
		PresentCall: func(args bashArgs) tools.ToolCallView { return tools.TerminalCallView{Title: args.Command} },
	})
	if err != nil {
		return err
	}
	service, ok := cordis.Get(ctx, tools.Key)
	if !ok || service == nil {
		return errors.New("tool-bash-persistent: tools service unavailable")
	}
	_, err = service.Register(ctx, definition)
	return err
}

// Plugin registers one owner-scoped persistent `bash` tool.
type Plugin struct {
	// wrapTerminals lets package tests intercept `ctx.terminals` calls.
	wrapTerminals func(terminalsAPI) terminalsAPI
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.PluginInject.
func (*Plugin) Inject() []string {
	return []string{tools.ServiceName, terminal.ServiceName, workingdirectory.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	resolved, err := resolveConfig(config)
	if err != nil {
		return err
	}
	service, ok := cordis.Get(ctx, terminal.Key)
	if !ok || service == nil {
		return errors.New("tool-bash-persistent: terminals service unavailable")
	}
	var terminals terminalsAPI = service
	if p.wrapTerminals != nil {
		terminals = p.wrapTerminals(terminals)
	}
	return registerPersistentBash(ctx, resolved, terminals)
}
