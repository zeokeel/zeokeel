// Port of DSH apps/desktop/src/fatal-recovery.ts (the decision half).
//
// DSH shows one native recovery dialog for the first fatal failure of a
// Desktop process: it writes the crash report first (bounded wait), then offers
// the actions the failure allows, and a loop keeps the dialog usable while
// "Get diagnostic report" writes and reveals the file.
//
// Go deviations (PARITY.md): the Go shell offers the actions it can perform.
// "Restart" and "Disable third-party plugins, back up profile patch, and
// restart" need Electron's `app.relaunch()` and DSH's Desktop profile with
// plugin management (HANDOFF D6/D16), so the dialog offers "Exit" and "Get
// diagnostic report" only. The report state machine, the detail budget and the
// tail truncation are DSH's.

package main

import (
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	desktophost "github.com/zeokeel/zeokeel/apps/desktop-host"
)

// Recovery detail budget and tail size (DSH fatal-recovery.ts).
const (
	// RecoveryDetailBudget bounds the dialog detail in characters.
	RecoveryDetailBudget = 1200
	// RecoveryDetailTailLines is how many error lines the dialog keeps.
	RecoveryDetailTailLines = 8
	// CrashReportWait bounds how long the dialog waits for the report file.
	CrashReportWait = time.Second
)

// RecoveryReportKind is the state of the crash report for one recovery.
type RecoveryReportKind int

// Crash report states.
const (
	// RecoveryReportPending means the write is still running.
	RecoveryReportPending RecoveryReportKind = iota
	// RecoveryReportFailed means nothing was written.
	RecoveryReportFailed
	// RecoveryReportReady means the file exists at the recorded path.
	RecoveryReportReady
)

// RecoveryReportState is the observed state of the crash report.
type RecoveryReportState struct {
	// Kind is the write state.
	Kind RecoveryReportKind
	// Path is the report path when Kind is RecoveryReportReady.
	Path string
}

// RecoveryAction is what the recovery dialog asked for.
type RecoveryAction string

// Recovery actions the Go shell performs.
const (
	// RecoveryExit stops the shell.
	RecoveryExit RecoveryAction = "exit"
	// RecoveryGetReport reveals the written crash report.
	RecoveryGetReport RecoveryAction = "report"
)

// RecoveryButton is one dialog button.
type RecoveryButton struct {
	// Label is the visible text.
	Label string
	// Action is what pressing it requests.
	Action RecoveryAction
}

// RecoveryReportLine renders the report status line of the dialog detail.
func RecoveryReportLine(messages Messages, state RecoveryReportState) string {
	switch state.Kind {
	case RecoveryReportPending:
		return "\n" + messages.ReportPending
	case RecoveryReportFailed:
		return "\n" + messages.ReportUnavailable
	case RecoveryReportReady:
		return "\n" + FillUpdateTemplate(messages.ReportWrittenTo, "path", state.Path)
	}
	return ""
}

// RecoveryButtons lists the dialog actions for one report state.
//
// DSH also offers "Restart" and (without an address conflict) "Disable
// third-party plugins, back up profile patch, and restart"; neither action
// exists in the Go shell (see the file comment).
func RecoveryButtons(messages Messages, reportAvailable bool) []RecoveryButton {
	buttons := []RecoveryButton{{Label: messages.ExitApplication, Action: RecoveryExit}}
	if reportAvailable {
		buttons = append(buttons, RecoveryButton{Label: messages.GetDiagnosticReport, Action: RecoveryGetReport})
	}
	return buttons
}

// RecoveryPrompt is one rendering of the recovery dialog.
type RecoveryPrompt struct {
	// Title is the dialog title.
	Title string
	// Message is the heading (DSH's `message` field); it changes after the
	// report has been revealed.
	Message string
	// Detail is the bounded explanation.
	Detail string
	// Buttons are the offered actions.
	Buttons []RecoveryButton
	// Default is the index of the default button.
	Default int
}

// RecoveryDetail renders the dialog detail: the error tail within the character
// budget, the report status line and the reinstall advice.
//
// An address conflict replaces the error tail with DSH's explanation, because
// the error itself is never the interesting part there.
func RecoveryDetail(diagnostic string, messages Messages, state RecoveryReportState, addressInUse bool) string {
	if addressInUse {
		return messages.StartupAddressInUse + RecoveryReportLine(messages, state)
	}
	advice := "\n\n" + messages.StartupReinstallAdvice
	report := RecoveryReportLine(messages, state)
	tail := joinLastLines(diagnostic, RecoveryDetailTailLines)
	budget := RecoveryDetailBudget - utf8.RuneCountInString(advice) - utf8.RuneCountInString(report) -
		utf8.RuneCountInString(messages.DiagnosticTruncated) - 1
	shortened := tail
	if utf8.RuneCountInString(tail) > budget {
		shortened = runeTail(tail, budget)
	}
	if shortened == diagnostic {
		return diagnostic + report + advice
	}
	return messages.DiagnosticTruncated + "\n" + shortened + report + advice
}

// FatalRecovery presents one fatal failure; later reports cannot replace it.
type FatalRecovery struct {
	// Messages is the shell catalog.
	Messages Messages
	// Present shows the dialog and returns the chosen action. It stays unset
	// until the toolkit is actually running (a dialog cannot be shown before
	// `App.Run`), so a startup failure writes its report and exits without a
	// dialog; SetPresenter/clearPresenter guard it across goroutines.
	Present func(RecoveryPrompt) RecoveryAction
	// Reveal shows a written report in the system file manager.
	Reveal func(path string) error
	// WriteReport persists the diagnostic and returns the file path.
	WriteReport func(diagnostic string, source CrashReportSource) (string, error)
	// Exit stops the shell.
	Exit func()
	// WaitReport overrides CrashReportWait in tests.
	WaitReport time.Duration
	// Notify explains a recovery operation that failed after the dialog.
	Notify func(format string, args ...any)

	mu        sync.Mutex
	presentMu sync.Mutex
	reported  bool
	state     RecoveryReportState
	done      chan struct{}
}

// Active reports whether this process already showed the recovery dialog.
func (r *FatalRecovery) Active() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reported
}

// Report handles one fatal failure.
//
// The report is written before the dialog opens, bounded by WaitReport, so the
// dialog can name the file; the dialog then loops until the user exits.
func (r *FatalRecovery) Report(diagnostic string, source CrashReportSource) {
	r.mu.Lock()
	if r.reported {
		r.mu.Unlock()
		return
	}
	r.reported = true
	r.state = RecoveryReportState{Kind: RecoveryReportPending}
	r.done = make(chan struct{})
	done := r.done
	r.mu.Unlock()

	r.startWrite(diagnostic, source, done)
	r.wait(done)
	message := r.Messages.FatalSummary
	for {
		prompt := RecoveryPrompt{
			Title:   r.Messages.StartupFailed,
			Message: message,
			Detail:  RecoveryDetail(diagnostic, r.Messages, r.state, addressInUse(diagnostic)),
			Buttons: RecoveryButtons(r.Messages, r.state.Kind != RecoveryReportFailed),
			Default: 0,
		}
		action := RecoveryExit
		if present := r.presenter(); present != nil {
			action = present(prompt)
		}
		if action != RecoveryGetReport || r.state.Kind == RecoveryReportFailed {
			// Exit is the only remaining action the Go shell performs.
			if r.Exit != nil {
				r.Exit()
			}
			return
		}
		r.wait(done)
		if r.state.Kind != RecoveryReportReady {
			continue
		}
		if r.Reveal != nil {
			if err := r.Reveal(r.state.Path); err != nil {
				r.warn("desktop: could not reveal crash report: %v", err)
				message = r.Messages.ReportRevealFailed
			} else {
				message = r.Messages.ReportShareHint
			}
		}
	}
}

// SetPresenter installs the dialog once the toolkit is running.
func (r *FatalRecovery) SetPresenter(present func(RecoveryPrompt) RecoveryAction) {
	r.presentMu.Lock()
	r.Present = present
	r.presentMu.Unlock()
}

// ClearPresenter removes the dialog; a later failure only writes its report.
func (r *FatalRecovery) ClearPresenter() {
	r.SetPresenter(nil)
}

// presenter reads the dialog under the lock.
func (r *FatalRecovery) presenter() func(RecoveryPrompt) RecoveryAction {
	r.presentMu.Lock()
	defer r.presentMu.Unlock()
	return r.Present
}

// startWrite persists the report in the background and closes done when the
// state is final.
func (r *FatalRecovery) startWrite(diagnostic string, source CrashReportSource, done chan struct{}) {
	if r.WriteReport == nil {
		r.mu.Lock()
		r.state = RecoveryReportState{Kind: RecoveryReportFailed}
		r.mu.Unlock()
		close(done)
		return
	}
	go func() {
		path, err := r.WriteReport(diagnostic, source)
		r.mu.Lock()
		switch {
		case err != nil || path == "":
			r.state = RecoveryReportState{Kind: RecoveryReportFailed}
		default:
			r.state = RecoveryReportState{Kind: RecoveryReportReady, Path: path}
		}
		r.mu.Unlock()
		if err != nil {
			r.warn("desktop: crash report could not be written: %v", err)
		}
		close(done)
	}()
}

// wait blocks until the report is final or the budget expires.
func (r *FatalRecovery) wait(done chan struct{}) {
	select {
	case <-done:
	case <-time.After(r.waitBudget()):
	}
}

func (r *FatalRecovery) waitBudget() time.Duration {
	if r.WaitReport > 0 {
		return r.WaitReport
	}
	return CrashReportWait
}

func (r *FatalRecovery) warn(format string, args ...any) {
	if r.Notify != nil {
		r.Notify(format, args...)
	}
}

// addressInUse reports the port conflict DSH recognises by its message text.
func addressInUse(diagnostic string) bool {
	return strings.Contains(diagnostic, "listen EADDRINUSE")
}

// joinLastLines keeps the last n lines of s.
func joinLastLines(s string, n int) string {
	lines := splitLines(s)
	if n > 0 && len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// splitLines splits on the separators JS
// `String.prototype.split(/\r\n|[\n\r\u2028\u2029]/u)` recognises, keeping
// empty fields (including a trailing one).
func splitLines(s string) []string {
	runes := []rune(s)
	fields := make([]string, 0, 8)
	current := make([]rune, 0, len(runes))
	for index := 0; index < len(runes); index++ {
		switch runes[index] {
		case '\r':
			if index+1 < len(runes) && runes[index+1] == '\n' {
				index++
			}
			fields = append(fields, string(current))
			current = current[:0]
		case '\n', '\u2028', '\u2029':
			fields = append(fields, string(current))
			current = current[:0]
		default:
			current = append(current, runes[index])
		}
	}
	return append(fields, string(current))
}

// runeTail keeps the last n runes of s.
func runeTail(s string, n int) string {
	if n <= 0 {
		return ""
	}
	total := utf8.RuneCountInString(s)
	if total <= n {
		return s
	}
	count := 0
	for index := range s {
		if total-count == n {
			return s[index:]
		}
		count++
	}
	return s
}

// fatalDiagnostic renders one error for the crash report.
//
// The rendering is the Host's bounded diagnostic (type: message, then the cause
// chain, 64 KiB); the error section is additionally capped at
// ErrorSectionMaxChars like DSH's `util.inspect` section.
func fatalDiagnostic(err error) string {
	if err == nil {
		return ""
	}
	return BoundedErrorSection(desktophost.FormatFatalDiagnostic(err))
}
