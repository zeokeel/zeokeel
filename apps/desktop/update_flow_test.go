// The whole update flow (update_flow.go) driven against a fake release API, a
// fake asset, and injected consent: this is the sequence the shell performs
// when the user chooses "Check for Updates…", minus the dialogs.

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// flowHarness is one scripted update run.
type flowHarness struct {
	// prompts records the questions in order.
	prompts []UpdatePrompt
	// answers decides each answer (nil means "yes to everything" except the
	// kinds listed as declined).
	declined map[UpdatePromptKind]bool
	// stages records progress.
	stages []UpdateStage
	// opened records the paths handed to the desktop.
	opened []string
	// tasks is what InspectTasks reports.
	tasks UpdateTaskReport
	// taskErr fails the inspection.
	taskErr error
	// reported reports whether InspectTasks was called.
	reported bool
}

// flowOptions builds the flow options of one harness.
func (h *flowHarness) flowOptions(t *testing.T, update UpdateOptions, dir string) UpdateFlowOptions {
	t.Helper()
	return UpdateFlowOptions{
		Messages: DefaultMessages,
		Update:   update,
		Dir:      dir,
		Open: func(path string) error {
			h.opened = append(h.opened, path)
			return nil
		},
		Confirm: func(_ context.Context, prompt UpdatePrompt) bool {
			h.prompts = append(h.prompts, prompt)
			return !h.declined[prompt.Kind]
		},
		InspectTasks: func(context.Context) (UpdateTaskReport, error) {
			h.reported = true
			return h.tasks, h.taskErr
		},
		Status: func(stage UpdateStage, _ UpdateCheck) {
			h.stages = append(h.stages, stage)
		},
	}
}

// promptKinds is the recorded question order.
func (h *flowHarness) promptKinds() []string {
	kinds := make([]string, 0, len(h.prompts))
	for _, prompt := range h.prompts {
		kinds = append(kinds, string(prompt.Kind))
	}
	return kinds
}

func TestRunUpdateInstallsTheVerifiedExecutable(t *testing.T) {
	content := []byte("new image")
	server, _ := updateServer(t, updateServerOptions{
		tag: "v0.2.0", asset: "ZeoKeel-win-x64.exe", content: content,
		sums:   digestLine(content, "ZeoKeel-win-x64.exe"),
		goos:   "windows",
		goarch: "amd64",
	})
	dir := t.TempDir()
	exe := filepath.Join(dir, "ZeoKeel.exe")
	if err := os.WriteFile(exe, []byte("old image"), 0o755); err != nil {
		t.Fatal(err)
	}
	harness := &flowHarness{}
	outcome, err := RunUpdate(context.Background(), func() UpdateFlowOptions {
		options := harness.flowOptions(t, UpdateOptions{
			APIBase: server.URL, Current: "0.1.0", GOOS: "windows", GOARCH: "amd64",
		}, filepath.Join(dir, "staging"))
		options.ExePath = exe
		return options
	}())
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Installed || !outcome.Downloaded || outcome.Deferred {
		t.Fatalf("outcome = %+v; want a completed install", outcome)
	}
	if got := strings.Join(harness.promptKinds(), ","); got != "download,install" {
		t.Fatalf("questions = %s; want download then install", got)
	}
	installed, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if string(installed) != string(content) {
		t.Fatalf("installed executable = %q; want the verified download", installed)
	}
	if outcome.Note != DefaultMessages.UpdateRestartNote {
		t.Fatalf("note = %q; want the restart sentence", outcome.Note)
	}
	if strings.Join(toStrings(harness.stages), ",") != "checking,downloading,installing" {
		t.Fatalf("stages = %v; want checking, downloading, installing", harness.stages)
	}
}

// toStrings renders stages for comparison.
func toStrings(stages []UpdateStage) []string {
	values := make([]string, 0, len(stages))
	for _, stage := range stages {
		values = append(values, string(stage))
	}
	return values
}

func TestRunUpdateReportsUpToDateWithoutQuestions(t *testing.T) {
	server, _ := updateServer(t, updateServerOptions{
		tag: "v0.1.0", asset: "ZeoKeel-linux-amd64.deb", content: []byte("x"),
	})
	harness := &flowHarness{}
	outcome, err := RunUpdate(context.Background(), harness.flowOptions(t, UpdateOptions{
		APIBase: server.URL, Current: "0.1.0",
	}, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Check.Available || len(harness.prompts) != 0 {
		t.Fatalf("outcome = %+v, questions = %v; an equal version asks nothing", outcome, harness.promptKinds())
	}
}

func TestRunUpdateStopsWhenTheUserDeclinesTheDownload(t *testing.T) {
	content := []byte("deb")
	server, _ := updateServer(t, updateServerOptions{
		tag: "v0.2.0", asset: "ZeoKeel-linux-amd64.deb", content: content,
		sums:   digestLine(content, "ZeoKeel-linux-amd64.deb"),
		goos:   "linux",
		goarch: "amd64",
	})
	dir := t.TempDir()
	harness := &flowHarness{declined: map[UpdatePromptKind]bool{PromptDownload: true}}
	outcome, err := RunUpdate(context.Background(), harness.flowOptions(t, UpdateOptions{
		APIBase: server.URL, Current: "0.1.0", GOOS: "linux", GOARCH: "amd64",
	}, dir))
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Deferred || outcome.Downloaded {
		t.Fatalf("outcome = %+v; want a deferral with nothing downloaded", outcome)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("declined download wrote %v", entries)
	}
}

func TestRunUpdateKeepsTheFileWhenTheInstallIsDeclined(t *testing.T) {
	content := []byte("new image")
	server, _ := updateServer(t, updateServerOptions{
		tag: "v0.2.0", asset: "ZeoKeel-win-x64.exe", content: content,
		sums:   digestLine(content, "ZeoKeel-win-x64.exe"),
		goos:   "windows",
		goarch: "amd64",
	})
	dir := t.TempDir()
	exe := filepath.Join(dir, "ZeoKeel.exe")
	if err := os.WriteFile(exe, []byte("old image"), 0o755); err != nil {
		t.Fatal(err)
	}
	harness := &flowHarness{declined: map[UpdatePromptKind]bool{PromptInstall: true}}
	options := harness.flowOptions(t, UpdateOptions{
		APIBase: server.URL, Current: "0.1.0", GOOS: "windows", GOARCH: "amd64",
	}, filepath.Join(dir, "staging"))
	options.ExePath = exe
	outcome, err := RunUpdate(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Deferred || !outcome.Downloaded || outcome.Installed {
		t.Fatalf("outcome = %+v; want a downloaded but uninstalled update", outcome)
	}
	if _, err := os.Stat(outcome.Download.Path); err != nil {
		t.Fatalf("the verified file must stay for a later install: %v", err)
	}
	if got := string(mustRead(t, exe)); got != "old image" {
		t.Fatalf("declining the install changed the executable to %q", got)
	}
	if !strings.Contains(outcome.Note, outcome.Download.Path) {
		t.Fatalf("note = %q; want the staged path", outcome.Note)
	}
}

// mustRead reads one file or fails.
func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestRunUpdateAsksBeforeStoppingTasks(t *testing.T) {
	content := []byte("new image")
	server, _ := updateServer(t, updateServerOptions{
		tag: "v0.2.0", asset: "ZeoKeel-win-x64.exe", content: content,
		sums:   digestLine(content, "ZeoKeel-win-x64.exe"),
		goos:   "windows",
		goarch: "amd64",
	})
	dir := t.TempDir()
	exe := filepath.Join(dir, "ZeoKeel.exe")
	if err := os.WriteFile(exe, []byte("old image"), 0o755); err != nil {
		t.Fatal(err)
	}
	harness := &flowHarness{tasks: UpdateTaskReport{Active: true}}
	options := harness.flowOptions(t, UpdateOptions{
		APIBase: server.URL, Current: "0.1.0", GOOS: "windows", GOARCH: "amd64",
	}, filepath.Join(dir, "staging"))
	options.ExePath = exe
	outcome, err := RunUpdate(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Installed {
		t.Fatalf("outcome = %+v; want the install to proceed", outcome)
	}
	if got := strings.Join(harness.promptKinds(), ","); got != "download,stop-tasks,install" {
		t.Fatalf("questions = %s; want download, stop-tasks, install", got)
	}
	if harness.prompts[1].Title != DefaultMessages.UpdateActiveTasks || harness.prompts[1].ConfirmLabel != DefaultMessages.UpdateStopTasks {
		t.Fatalf("stop-tasks prompt = %+v; want DSH's updateActiveTasks wording", harness.prompts[1])
	}
}

func TestRunUpdateLeavesTheUpdateStagedWhenTasksKeepRunning(t *testing.T) {
	// Pinned to the Windows executable-replace step: a host .deb plans as
	// "manual" for a non-root user without pkexec (CI), which never reaches
	// the stop-tasks question this test is about.
	content := []byte("new image")
	server, _ := updateServer(t, updateServerOptions{
		tag: "v0.2.0", asset: "ZeoKeel-win-x64.exe", content: content,
		sums:   digestLine(content, "ZeoKeel-win-x64.exe"),
		goos:   "windows",
		goarch: "amd64",
	})
	dir := t.TempDir()
	exe := filepath.Join(dir, "ZeoKeel.exe")
	if err := os.WriteFile(exe, []byte("old image"), 0o755); err != nil {
		t.Fatal(err)
	}
	harness := &flowHarness{
		tasks:    UpdateTaskReport{Active: true},
		declined: map[UpdatePromptKind]bool{PromptStopTasks: true},
	}
	options := harness.flowOptions(t, UpdateOptions{
		APIBase: server.URL, Current: "0.1.0", GOOS: "windows", GOARCH: "amd64",
	}, filepath.Join(dir, "staging"))
	options.ExePath = exe
	outcome, err := RunUpdate(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Deferred || !outcome.Downloaded || outcome.Installed {
		t.Fatalf("outcome = %+v; want the update staged and not installed", outcome)
	}
	if got := strings.Join(harness.promptKinds(), ","); got != "download,stop-tasks" {
		t.Fatalf("questions = %s; want no install question after declining", got)
	}
	if got := string(mustRead(t, exe)); got != "old image" {
		t.Fatalf("running executable = %q; declining must leave it untouched", got)
	}
}

func TestRunUpdateHandsAManualAssetToTheDesktop(t *testing.T) {
	content := []byte("dmg")
	server, _ := updateServer(t, updateServerOptions{
		tag: "v0.2.0", asset: "ZeoKeel-mac-arm64.dmg", content: content,
		sums:   digestLine(content, "ZeoKeel-mac-arm64.dmg"),
		goos:   "darwin",
		goarch: "arm64",
	})
	dir := t.TempDir()
	harness := &flowHarness{}
	outcome, err := RunUpdate(context.Background(), harness.flowOptions(t, UpdateOptions{
		APIBase: server.URL, Current: "0.1.0", GOOS: "darwin", GOARCH: "arm64",
	}, dir))
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Manual || !outcome.Downloaded || outcome.Installed {
		t.Fatalf("outcome = %+v; want a manual install", outcome)
	}
	if outcome.Step.Kind != InstallManual || len(harness.opened) != 1 || harness.opened[0] != outcome.Download.Path {
		t.Fatalf("opened = %v, step = %+v; want the downloaded dmg opened", harness.opened, outcome.Step)
	}
	if !strings.Contains(outcome.Note, outcome.Download.Path) {
		t.Fatalf("note = %q; want the download path", outcome.Note)
	}
	if got := strings.Join(harness.promptKinds(), ","); got != "download" {
		t.Fatalf("questions = %s; a manual asset needs no install question", got)
	}
}

func TestRunUpdateFailsOnAnUnverifiedDownload(t *testing.T) {
	content := []byte("tampered")
	server, _ := updateServer(t, updateServerOptions{
		tag: "v0.2.0", asset: "ZeoKeel-linux-amd64.deb", content: content,
		sums:   digestLine([]byte("expected bytes"), "ZeoKeel-linux-amd64.deb"),
		goos:   "linux",
		goarch: "amd64",
	})
	harness := &flowHarness{}
	outcome, err := RunUpdate(context.Background(), harness.flowOptions(t, UpdateOptions{
		APIBase: server.URL, Current: "0.1.0", GOOS: "linux", GOARCH: "amd64",
	}, t.TempDir()))
	if !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("error = %v; want ErrChecksumMismatch", err)
	}
	if outcome.Installed || outcome.Downloaded {
		t.Fatalf("outcome = %+v; a bad download must not be staged", outcome)
	}
}

func TestRunUpdateNeedsAnAssetForThisPlatform(t *testing.T) {
	server, _ := updateServer(t, updateServerOptions{
		tag: "v0.2.0", asset: "ZeoKeel-linux-amd64.deb", content: []byte("deb"),
		sums:      digestLine([]byte("deb"), "ZeoKeel-linux-amd64.deb"),
		omitAsset: true,
	})
	harness := &flowHarness{}
	_, err := RunUpdate(context.Background(), harness.flowOptions(t, UpdateOptions{
		APIBase: server.URL, Current: "0.1.0",
	}, t.TempDir()))
	if !errors.Is(err, ErrNoUpdateAsset) {
		t.Fatalf("error = %v; want ErrNoUpdateAsset", err)
	}
	if len(harness.prompts) != 0 {
		t.Fatalf("questions = %v; an unusable release asks nothing", harness.promptKinds())
	}
}

func TestRunUpdateSurfacesATaskInspectionFailure(t *testing.T) {
	content := []byte("new image")
	server, _ := updateServer(t, updateServerOptions{
		tag: "v0.2.0", asset: "ZeoKeel-win-x64.exe", content: content,
		sums:   digestLine(content, "ZeoKeel-win-x64.exe"),
		goos:   "windows",
		goarch: "amd64",
	})
	dir := t.TempDir()
	harness := &flowHarness{taskErr: errors.New("host is stopping")}
	options := harness.flowOptions(t, UpdateOptions{
		APIBase: server.URL, Current: "0.1.0", GOOS: "windows", GOARCH: "amd64",
	}, filepath.Join(dir, "staging"))
	options.ExePath = filepath.Join(dir, "ZeoKeel.exe")
	if err := os.WriteFile(options.ExePath, []byte("old image"), 0o755); err != nil {
		t.Fatal(err)
	}
	outcome, err := RunUpdate(context.Background(), options)
	if err == nil || !strings.Contains(err.Error(), "inspect tasks") {
		t.Fatalf("error = %v; want the inspection failure", err)
	}
	if outcome.Installed {
		t.Fatal("a failed inspection must not install")
	}
}

func TestUpdatePromptsCarryDSHWording(t *testing.T) {
	check := UpdateCheck{Latest: "0.2.0", AssetName: "ZeoKeel-linux-amd64.deb"}
	download := UpdateDownloadPrompt(DefaultMessages, check)
	if download.Kind != PromptDownload || download.Title != DefaultMessages.UpdateTitle {
		t.Fatalf("download prompt = %+v", download)
	}
	for _, want := range []string{"New version available: 0.2.0", DefaultMessages.UpdateDetail, "ZeoKeel-linux-amd64.deb"} {
		if !strings.Contains(download.Body, want) {
			t.Fatalf("download prompt body is missing %q:\n%s", want, download.Body)
		}
	}
	if download.ConfirmLabel != "Download update" || download.CancelLabel != "Later" {
		t.Fatalf("download buttons = %q / %q; want DSH's updateDownload / updateLater", download.ConfirmLabel, download.CancelLabel)
	}

	step := InstallStep{Kind: InstallReplaceExecutable, Detail: "Replaces the running executable."}
	install := UpdateInstallPrompt(DefaultMessages, check, step)
	if install.Kind != PromptInstall || !strings.Contains(install.Body, step.Detail) ||
		!strings.Contains(install.Body, "Version 0.2.0 is ready to install") {
		t.Fatalf("install prompt = %+v", install)
	}
	if install.ConfirmLabel != "Install update" || install.CancelLabel != "Later" {
		t.Fatalf("install buttons = %q / %q", install.ConfirmLabel, install.CancelLabel)
	}

	stop := UpdateStopTasksPrompt(DefaultMessages)
	if stop.Kind != PromptStopTasks || stop.Title != "Tasks are still in progress" || stop.ConfirmLabel != "Stop tasks and update" {
		t.Fatalf("stop-tasks prompt = %+v", stop)
	}

	if got := FillUpdateTemplate("Version {version} of {asset}", "version", "1.2.3"); got != "Version 1.2.3 of {asset}" {
		t.Fatalf("FillUpdateTemplate = %q; only the named placeholder is replaced", got)
	}
}
