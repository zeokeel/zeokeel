// Port of DSH apps/desktop/tests/fatal-recovery.spec.ts (dialog copy, report
// state machine and the "Get diagnostic report" loop).

package main

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRecoveryButtonsOfferWhatTheShellCanDo(t *testing.T) {
	withReport := RecoveryButtons(DefaultMessages, true)
	if len(withReport) != 2 || withReport[0].Action != RecoveryExit || withReport[1].Action != RecoveryGetReport {
		t.Fatalf("buttons = %+v; want exit then the report", withReport)
	}
	if withReport[1].Label != DefaultMessages.GetDiagnosticReport {
		t.Fatalf("report label = %q; want %q", withReport[1].Label, DefaultMessages.GetDiagnosticReport)
	}
	withoutReport := RecoveryButtons(DefaultMessages, false)
	if len(withoutReport) != 1 || withoutReport[0].Action != RecoveryExit {
		t.Fatalf("buttons = %+v; want exit only", withoutReport)
	}
}

func TestRecoveryReportLineNamesTheFile(t *testing.T) {
	messages := DefaultMessages
	if got := RecoveryReportLine(messages, RecoveryReportState{Kind: RecoveryReportPending}); got != "\n"+messages.ReportPending {
		t.Fatalf("pending line = %q", got)
	}
	if got := RecoveryReportLine(messages, RecoveryReportState{Kind: RecoveryReportFailed}); got != "\n"+messages.ReportUnavailable {
		t.Fatalf("failed line = %q", got)
	}
	got := RecoveryReportLine(messages, RecoveryReportState{Kind: RecoveryReportReady, Path: "/logs/crash-1-main.log"})
	if !strings.Contains(got, "/logs/crash-1-main.log") || !strings.Contains(got, "Diagnostic report:") {
		t.Fatalf("ready line = %q; want the path in the report line", got)
	}
}

func TestRecoveryDetailKeepsOnlyTheErrorTail(t *testing.T) {
	messages := DefaultMessages
	short := "line one"
	detail := RecoveryDetail(short, messages, RecoveryReportState{Kind: RecoveryReportFailed}, false)
	if !strings.HasPrefix(detail, short) || !strings.Contains(detail, messages.StartupReinstallAdvice) {
		t.Fatalf("detail = %q; want the whole error plus the advice", detail)
	}
	if strings.Contains(detail, messages.DiagnosticTruncated) {
		t.Fatal("a short error must not be marked as shortened")
	}

	var lines []string
	for index := 0; index < 40; index++ {
		lines = append(lines, strings.Repeat("e", 90)+string(rune('a'+index%26)))
	}
	long := strings.Join(lines, "\n")
	truncated := RecoveryDetail(long, messages, RecoveryReportState{Kind: RecoveryReportFailed}, false)
	if !strings.Contains(truncated, messages.DiagnosticTruncated) {
		t.Fatal("a long error must state that the details were shortened")
	}
	if strings.Contains(truncated, lines[0]) {
		t.Fatal("the head of a long error must be dropped")
	}
	if !strings.Contains(truncated, lines[len(lines)-1]) {
		t.Fatal("the tail of a long error must be kept")
	}
	if limit := RecoveryDetailBudget + len([]rune(messages.DiagnosticTruncated)); len([]rune(truncated)) > limit {
		t.Fatalf("detail length %d exceeds the dialog budget %d", len([]rune(truncated)), limit)
	}

	conflict := RecoveryDetail("Error: listen EADDRINUSE: 127.0.0.1:1", messages,
		RecoveryReportState{Kind: RecoveryReportFailed}, true)
	if !strings.HasPrefix(conflict, messages.StartupAddressInUse) {
		t.Fatalf("address conflict detail = %q; want DSH's explanation", conflict)
	}
}

func TestSplitLinesFollowsJSSeparators(t *testing.T) {
	cases := map[string][]string{
		"a\nb":     {"a", "b"},
		"a\r\nb":   {"a", "b"},
		"a\rb":     {"a", "b"},
		"a\u2028b": {"a", "b"},
		"a\u2029b": {"a", "b"},
		"a\n":      {"a", ""},
		"":         {""},
	}
	for input, want := range cases {
		got := splitLines(input)
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("splitLines(%q) = %v; want %v", input, got, want)
		}
	}
}

func TestRuneTailKeepsWholeCharacters(t *testing.T) {
	cases := []struct {
		input string
		n     int
		want  string
	}{
		{"abcdef", 3, "def"},
		{"abcdef", 0, ""},
		{"abcdef", 10, "abcdef"},
		{"错误信息", 2, "信息"},
	}
	for _, testCase := range cases {
		if got := runeTail(testCase.input, testCase.n); got != testCase.want {
			t.Fatalf("runeTail(%q, %d) = %q; want %q", testCase.input, testCase.n, got, testCase.want)
		}
	}
}

func TestFatalRecoveryWritesTheReportBeforeTheDialog(t *testing.T) {
	var prompts []RecoveryPrompt
	var exits int
	recovery := &FatalRecovery{
		Messages: DefaultMessages,
		WriteReport: func(diagnostic string, source CrashReportSource) (string, error) {
			if diagnostic != "boom" || source != CrashSourceHost {
				t.Fatalf("write called with %q, %q", diagnostic, source)
			}
			return "/logs/crash-1-host.log", nil
		},
		Present: func(prompt RecoveryPrompt) RecoveryAction {
			prompts = append(prompts, prompt)
			return RecoveryExit
		},
		Exit: func() { exits++ },
	}
	recovery.Report("boom", CrashSourceHost)
	if len(prompts) != 1 || exits != 1 {
		t.Fatalf("prompts = %d, exits = %d; want one dialog then exit", len(prompts), exits)
	}
	if !strings.Contains(prompts[0].Detail, "/logs/crash-1-host.log") {
		t.Fatalf("detail = %q; want the report path", prompts[0].Detail)
	}
	if prompts[0].Title != DefaultMessages.StartupFailed || prompts[0].Message != DefaultMessages.FatalSummary {
		t.Fatalf("prompt = %+v; want DSH's title and heading", prompts[0])
	}
	// A later failure cannot replace the first dialog.
	recovery.Report("later", CrashSourceMain)
	if len(prompts) != 1 {
		t.Fatalf("prompts = %d; want the first report only", len(prompts))
	}
	if !recovery.Active() {
		t.Fatal("the recovery must stay active after reporting")
	}
}

func TestFatalRecoveryRevealsTheReportAndKeepsTheDialog(t *testing.T) {
	var prompts []RecoveryPrompt
	var revealed []string
	messages := DefaultMessages
	recovery := &FatalRecovery{
		Messages:    messages,
		WriteReport: func(string, CrashReportSource) (string, error) { return "/logs/r.log", nil },
		Reveal:      func(path string) error { revealed = append(revealed, path); return nil },
		Present: func(prompt RecoveryPrompt) RecoveryAction {
			prompts = append(prompts, prompt)
			if len(prompts) == 1 {
				return RecoveryGetReport
			}
			return RecoveryExit
		},
		Exit: func() {},
	}
	recovery.Report("boom", CrashSourceMain)
	if len(revealed) != 1 || revealed[0] != "/logs/r.log" {
		t.Fatalf("revealed = %v; want the written report", revealed)
	}
	if len(prompts) != 2 {
		t.Fatalf("prompts = %d; want the dialog again after revealing", len(prompts))
	}
	if prompts[1].Message != messages.ReportShareHint {
		t.Fatalf("second heading = %q; want the share hint", prompts[1].Message)
	}
}

func TestFatalRecoveryExplainsAFailedRevealOrAWrite(t *testing.T) {
	messages := DefaultMessages
	var prompts []RecoveryPrompt
	recovery := &FatalRecovery{
		Messages:    messages,
		WriteReport: func(string, CrashReportSource) (string, error) { return "/logs/r.log", nil },
		Reveal:      func(string) error { return errors.New("no file manager") },
		Present: func(prompt RecoveryPrompt) RecoveryAction {
			prompts = append(prompts, prompt)
			if len(prompts) == 1 {
				return RecoveryGetReport
			}
			return RecoveryExit
		},
		Exit: func() {},
	}
	recovery.Report("boom", CrashSourceMain)
	if len(prompts) != 2 || prompts[1].Message != messages.ReportRevealFailed {
		t.Fatalf("prompts = %+v; want the reveal failure heading", prompts)
	}

	var failedPrompts []RecoveryPrompt
	failed := &FatalRecovery{
		Messages:    messages,
		WriteReport: func(string, CrashReportSource) (string, error) { return "", errors.New("disk full") },
		Present: func(prompt RecoveryPrompt) RecoveryAction {
			failedPrompts = append(failedPrompts, prompt)
			return RecoveryExit
		},
		Exit:   func() {},
		Notify: func(string, ...any) {},
	}
	failed.Report("boom", CrashSourceMain)
	if len(failedPrompts) != 1 {
		t.Fatalf("prompts = %d; want one", len(failedPrompts))
	}
	if len(failedPrompts[0].Buttons) != 1 {
		t.Fatalf("buttons = %+v; an unwritten report has no report button", failedPrompts[0].Buttons)
	}
	if !strings.Contains(failedPrompts[0].Detail, messages.ReportUnavailable) {
		t.Fatal("the detail must explain that the report was not written")
	}
}

func TestFatalRecoveryWithoutAToolkitStillExits(t *testing.T) {
	var exits int
	recovery := &FatalRecovery{
		Messages:    DefaultMessages,
		WriteReport: func(string, CrashReportSource) (string, error) { return "", nil },
		Exit:        func() { exits++ },
	}
	recovery.Report("boom", CrashSourceMain)
	if exits != 1 {
		t.Fatalf("exits = %d; want one", exits)
	}
}

func TestFatalRecoveryBoundsTheWaitForTheReport(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	finished := make(chan struct{})
	recovery := &FatalRecovery{
		Messages:    DefaultMessages,
		WaitReport:  10 * time.Millisecond,
		WriteReport: func(string, CrashReportSource) (string, error) { <-release; return "/logs/slow.log", nil },
		Present: func(prompt RecoveryPrompt) RecoveryAction {
			close(finished)
			return RecoveryExit
		},
		Exit: func() {},
	}
	go recovery.Report("boom", CrashSourceMain)
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("the dialog waited for a report that missed its budget")
	}
}

func TestFatalRecoveryPresentersCanBeDetached(t *testing.T) {
	var prompts int
	recovery := &FatalRecovery{
		Messages:    DefaultMessages,
		WriteReport: func(string, CrashReportSource) (string, error) { return "/logs/r.log", nil },
		Exit:        func() {},
	}
	recovery.SetPresenter(func(RecoveryPrompt) RecoveryAction {
		prompts++
		return RecoveryExit
	})
	recovery.Report("boom", CrashSourceMain)
	if prompts != 1 {
		t.Fatalf("prompts = %d; want the attached dialog", prompts)
	}

	// A detached presenter (the toolkit is gone) must not be called again.
	detached := &FatalRecovery{
		Messages:    DefaultMessages,
		WriteReport: func(string, CrashReportSource) (string, error) { return "/logs/r.log", nil },
		Exit:        func() {},
	}
	detached.SetPresenter(func(RecoveryPrompt) RecoveryAction { t.Fatal("detached presenter was called"); return RecoveryExit })
	detached.ClearPresenter()
	detached.Report("boom", CrashSourceMain)
}
