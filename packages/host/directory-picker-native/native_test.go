// Ports DSH packages/host/directory-picker-native/tests/native-picker.spec.ts,
// win32-dialog.spec.ts, win32-dialog-logic.spec.ts and service.spec.ts.

package directorypickernative

import (
	"context"
	"errors"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	directorypicker "github.com/zeokeel/zeokeel/packages/host/directory-picker"
	nativecommand "github.com/zeokeel/zeokeel/packages/util/native-command"
)

type call struct {
	command string
	args    []string
	window  nativecommand.Window
}

type script struct {
	mu      sync.Mutex
	calls   []call
	answers []func() (nativecommand.NativeCommandResult, error)
}

func (s *script) run(_ context.Context, command string, args []string, window nativecommand.Window) (nativecommand.NativeCommandResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, call{command, args, window})
	answer := s.answers[0]
	s.answers = s.answers[1:]
	return answer()
}

func stdout(text string) func() (nativecommand.NativeCommandResult, error) {
	return func() (nativecommand.NativeCommandResult, error) {
		return nativecommand.NativeCommandResult{Stdout: text}, nil
	}
}

func failure(code any, message string) func() (nativecommand.NativeCommandResult, error) {
	return func() (nativecommand.NativeCommandResult, error) {
		return nativecommand.NativeCommandResult{}, &nativecommand.CommandError{Message: message, Code: code}
	}
}

func deref(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

func TestServiceRegistersTheNativeCapability(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	picker, ok := root.Get(directorypicker.Key)
	if !ok || picker.Capability().Kind() != "native" || picker.Capability() != picker.Capability() {
		t.Fatal("native capability not provided")
	}
}

func TestOpensTheMacPanelAndMapsAnEmptyAnswerToNil(t *testing.T) {
	s := &script{answers: []func() (nativecommand.NativeCommandResult, error){stdout("/Users/test/project/\n"), stdout("\n")}}
	got, err := PickNativeDirectory(context.Background(), DirectoryPickerInternals{Platform: "darwin", Run: s.run})
	if err != nil || deref(got) != "/Users/test/project/" {
		t.Fatal(deref(got), err)
	}
	c := s.calls[0]
	if c.command != "osascript" || !reflect.DeepEqual(c.args[:3], []string{"-l", "JavaScript", "-e"}) || c.args[4] != DialogTitle || c.window != "hidden" {
		t.Fatalf("%+v", c)
	}
	if !strings.Contains(c.args[3], "NSOpenPanel") || !strings.Contains(c.args[3], "'paste:', 'v'") {
		t.Fatal("panel source")
	}
	if got, err := PickNativeDirectory(context.Background(), DirectoryPickerInternals{Platform: "darwin", Run: s.run}); got != nil || err != nil {
		t.Fatal(deref(got), err)
	}
}

func TestSurfacesAMacPanelFailure(t *testing.T) {
	s := &script{answers: []func() (nativecommand.NativeCommandResult, error){failure(1, "command failed")}}
	if _, err := PickNativeDirectory(context.Background(), DirectoryPickerInternals{Platform: "darwin", Run: s.run}); err == nil || err.Error() != "command failed" {
		t.Fatal(err)
	}
}

func TestUsesTheWin32DialogWithNoFallback(t *testing.T) {
	s := &script{}
	selected := `C:\work\selected`
	got, err := PickNativeDirectory(context.Background(), DirectoryPickerInternals{Platform: "win32", Run: s.run, PickWin32Dialog: func(context.Context) (*string, error) { return &selected, nil }})
	if err != nil || deref(got) != selected || len(s.calls) != 0 {
		t.Fatal(deref(got), err)
	}
	_, err = PickNativeDirectory(context.Background(), DirectoryPickerInternals{Platform: "win32", Run: s.run, PickWin32Dialog: func(context.Context) (*string, error) { return nil, errors.New("dialog unavailable") }})
	if err == nil || err.Error() != "dialog unavailable" || len(s.calls) != 0 {
		t.Fatal(err)
	}
}

func TestLinuxZenityThenKDialog(t *testing.T) {
	s := &script{answers: []func() (nativecommand.NativeCommandResult, error){failure("ENOENT", "spawn zenity ENOENT"), stdout("/home/test/project\n")}}
	got, err := PickNativeDirectory(context.Background(), DirectoryPickerInternals{Platform: "linux", Run: s.run})
	if err != nil || deref(got) != "/home/test/project" {
		t.Fatal(deref(got), err)
	}
	if s.calls[0].command != "zenity" || s.calls[1].command != "kdialog" {
		t.Fatal(s.calls)
	}
	if !reflect.DeepEqual(s.calls[0].args, []string{"--file-selection", "--directory", "--title=Select Workspace Directory"}) ||
		!reflect.DeepEqual(s.calls[1].args, []string{"--getexistingdirectory", ".", "--title", "Select Workspace Directory"}) {
		t.Fatal(s.calls)
	}
}

func TestLinuxCancellationAndMissingPicker(t *testing.T) {
	cases := []struct {
		answers []func() (nativecommand.NativeCommandResult, error)
		err     string
	}{
		{[]func() (nativecommand.NativeCommandResult, error){failure(1, "cancel")}, ""},
		{[]func() (nativecommand.NativeCommandResult, error){failure("ENOENT", "x"), failure(1, "cancel")}, ""},
		{[]func() (nativecommand.NativeCommandResult, error){failure("ENOENT", "x"), failure("ENOENT", "x")}, "install zenity or kdialog"},
		{[]func() (nativecommand.NativeCommandResult, error){failure(2, "command failed")}, "command failed"},
		{[]func() (nativecommand.NativeCommandResult, error){failure("ENOENT", "x"), failure(2, "command failed")}, "command failed"},
	}
	for _, c := range cases {
		s := &script{answers: c.answers}
		got, err := PickNativeDirectory(context.Background(), DirectoryPickerInternals{Platform: "linux", Run: s.run})
		if c.err == "" && (got != nil || err != nil) || c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
			t.Fatal(c.err, deref(got), err)
		}
	}
}

// Empty command output is a cancel, not an empty path.
func TestMapsEmptyCommandOutputToCancellation(t *testing.T) {
	s := &script{answers: []func() (nativecommand.NativeCommandResult, error){stdout("")}}
	if got, err := PickNativeDirectory(context.Background(), DirectoryPickerInternals{Platform: "linux", Run: s.run}); got != nil || err != nil {
		t.Fatal(deref(got), err)
	}
}

// Only an exit code that is exactly one is a cancel: a primitive error or a
// non-numeric code surfaces (DSH `errorCode` type check).
func TestDoesNotMistakeInvalidCodesForCancellation(t *testing.T) {
	for _, code := range []any{true, "7", 1.5, []any{1}} {
		s := &script{answers: []func() (nativecommand.NativeCommandResult, error){failure(code, "failed")}}
		if _, err := PickNativeDirectory(context.Background(), DirectoryPickerInternals{Platform: "linux", Run: s.run}); err == nil || err.Error() != "failed" {
			t.Fatalf("code %v: %v", code, err)
		}
	}
}

// An absent platform override uses the host platform.
func TestUsesTheHostPlatformWithoutAnOverride(t *testing.T) {
	if hostPlatform() != "linux" {
		t.Skip("the host platform has no command tier to observe")
	}
	s := &script{answers: []func() (nativecommand.NativeCommandResult, error){stdout("/default/platform\n")}}
	got, err := PickNativeDirectory(context.Background(), DirectoryPickerInternals{Run: s.run})
	if err != nil || deref(got) != "/default/platform" || s.calls[0].command != "zenity" {
		t.Fatal(deref(got), err, s.calls)
	}
}

// Without a platform override on Windows the dialog tier answers.
func TestUsesTheDialogTierOnWindowsWithoutAnOverride(t *testing.T) {
	if hostPlatform() != "win32" {
		t.Skip("the Win32 tier is the default tier on Windows only")
	}
	selected := `C:\default\platform`
	got, err := PickNativeDirectory(context.Background(), DirectoryPickerInternals{
		PickWin32Dialog: func(context.Context) (*string, error) { return &selected, nil },
	})
	if err != nil || deref(got) != selected {
		t.Fatal(deref(got), err)
	}
}

// The Win32 tier has no fallback: where the Win32 surface is unavailable (a
// non-Windows host), the dialog failure surfaces as-is and no command is
// spawned (DSH: koffi is a guaranteed dependency, so no PowerShell tier).
func TestWin32TierHasNoFallbackWhenTheSurfaceIsMissing(t *testing.T) {
	s := &script{}
	_, err := PickNativeDirectory(context.Background(), DirectoryPickerInternals{Platform: "win32", Run: s.run})
	if runtime.GOOS == "windows" {
		// The real dialog is unavailable in this headless test process.
		if err == nil {
			t.Skip("a real Win32 dialog is available in this process")
		}
	} else if err == nil || !strings.Contains(err.Error(), "only available on Windows") {
		t.Fatalf("err = %v", err)
	}
	if len(s.calls) != 0 {
		t.Fatalf("spawned %v", s.calls)
	}
}

// The default command adapter never invokes a shell, and a missing desktop
// picker degrades to DSH's installation hint.
func TestMissingDesktopPickerDegradesToTheInstallationHint(t *testing.T) {
	run := nativecommand.RunNativeCommand
	_, err := PickNativeDirectory(context.Background(), DirectoryPickerInternals{Platform: "linux", Run: run})
	switch {
	case err == nil:
		// zenity or kdialog answered (or was cancelled): nothing to assert.
	case strings.Contains(err.Error(), "install zenity or kdialog"):
		// The degradation path.
	case strings.Contains(err.Error(), "command failed") || strings.Contains(err.Error(), "exit status"):
		t.Fatalf("a present picker failed: %v", err)
	default:
		t.Fatalf("err = %v", err)
	}
}

func TestDoesNotConvertCallerAbortsIntoCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := &script{answers: []func() (nativecommand.NativeCommandResult, error){failure(1, "command failed")}}
	if _, err := PickNativeDirectory(ctx, DirectoryPickerInternals{Platform: "linux", Run: s.run}); err == nil || err.Error() != "command failed" {
		t.Fatal(err)
	}
}

func TestReportsUnsupportedPlatforms(t *testing.T) {
	if _, err := PickNativeDirectory(context.Background(), DirectoryPickerInternals{Platform: "aix"}); err == nil || !strings.Contains(err.Error(), "unsupported on aix") {
		t.Fatal(err)
	}
}

// --- RunFolderDialog ---

const eFail = int32(-2147467259) // 0x80004005

type fakeDialog struct {
	log                        *[]string
	setOptions, setTitle, show int32
	result                     Win32FolderDialogResult
	options                    uint32
	title                      string
}

func (d *fakeDialog) SetOptions(o uint32) int32 {
	*d.log = append(*d.log, "options")
	d.options = o
	return d.setOptions
}
func (d *fakeDialog) SetTitle(t string) int32 {
	*d.log = append(*d.log, "title")
	d.title = t
	return d.setTitle
}
func (d *fakeDialog) Show() int32 { *d.log = append(*d.log, "show"); return d.show }
func (d *fakeDialog) ResultPath() Win32FolderDialogResult {
	*d.log = append(*d.log, "result")
	return d.result
}
func (d *fakeDialog) Release() { *d.log = append(*d.log, "release") }

type fakeBindings struct {
	log    []string
	coInit int32
	dialog *fakeDialog
}

func (b *fakeBindings) SetThreadDpiAwareness() { b.log = append(b.log, "dpi") }
func (b *fakeBindings) CoInitializeSta() int32 { b.log = append(b.log, "coinit"); return b.coInit }
func (b *fakeBindings) CoUninitialize()        { b.log = append(b.log, "uninit") }
func (b *fakeBindings) CreateFolderDialog() (Win32FolderDialog, error) {
	b.log = append(b.log, "create")
	b.dialog.log = &b.log
	return b.dialog, nil
}
func (b *fakeBindings) CurrentThreadID() uint32 { return 4242 }
func (b *fakeBindings) PressAltForForeground()  { b.log = append(b.log, "alt") }

func world(mutate func(*fakeDialog), coInit int32) *fakeBindings {
	dialog := &fakeDialog{result: Win32FolderDialogResult{Path: `C:\picked\目录`}}
	if mutate != nil {
		mutate(dialog)
	}
	return &fakeBindings{coInit: coInit, dialog: dialog}
}

func TestRunFolderDialogSequencesTheConversation(t *testing.T) {
	b := world(nil, 0)
	got, err := RunFolderDialog(b, "Pick", func(id uint32) {
		if id != 4242 {
			t.Fatal(id)
		}
		b.log = append(b.log, "showing")
	})
	if err != nil || deref(got) != `C:\picked\目录` {
		t.Fatal(deref(got), err)
	}
	want := []string{"dpi", "coinit", "create", "options", "title", "showing", "alt", "show", "result", "release", "uninit"}
	if !reflect.DeepEqual(b.log, want) || b.dialog.options != FosPickFolders|FosForceFileSystem|FosNoChangeDir || b.dialog.title != "Pick" {
		t.Fatal(b.log)
	}
}

func TestRunFolderDialogOutcomes(t *testing.T) {
	cancelled := world(func(d *fakeDialog) { d.show = HresultCancelled }, 0)
	if got, err := RunFolderDialog(cancelled, "Pick", func(uint32) {}); got != nil || err != nil || strings.Contains(strings.Join(cancelled.log, ","), "result") {
		t.Fatal(cancelled.log)
	}
	if got, _ := RunFolderDialog(world(nil, 1), "Pick", func(uint32) {}); deref(got) != `C:\picked\目录` {
		t.Fatal("S_FALSE rejected")
	}
	failed := world(nil, eFail)
	if _, err := RunFolderDialog(failed, "Pick", func(uint32) {}); err == nil || err.Error() != "CoInitializeEx failed: HRESULT 0x80004005" || !reflect.DeepEqual(failed.log, []string{"dpi", "coinit"}) {
		t.Fatal(err, failed.log)
	}
	for what, mutate := range map[string]func(*fakeDialog){
		"SetOptions": func(d *fakeDialog) { d.setOptions = eFail },
		"SetTitle":   func(d *fakeDialog) { d.setTitle = eFail },
		"Show":       func(d *fakeDialog) { d.show = eFail },
		"GetResult":  func(d *fakeDialog) { d.result = Win32FolderDialogResult{HR: eFail} },
	} {
		b := world(mutate, 0)
		_, err := RunFolderDialog(b, "Pick", func(uint32) {})
		tail := b.log[len(b.log)-2:]
		if err == nil || err.Error() != what+" failed: HRESULT 0x80004005" || !reflect.DeepEqual(tail, []string{"release", "uninit"}) {
			t.Fatal(what, err, b.log)
		}
	}
}

// --- PickWin32Directory ---

type fakeWorker struct {
	events chan Win32DialogEvent
	killed chan struct{}
	once   sync.Once
}

func newFakeWorker() *fakeWorker {
	return &fakeWorker{events: make(chan Win32DialogEvent, 8), killed: make(chan struct{})}
}
func (w *fakeWorker) Events() <-chan Win32DialogEvent { return w.events }
func (w *fakeWorker) Kill()                           { w.once.Do(func() { close(w.killed) }) }
func (w *fakeWorker) send(m Win32DialogWorkerMessage) { w.events <- Win32DialogEvent{Message: &m} }

func internalsFor(w *fakeWorker, closes chan uint32) Win32DialogInternals {
	return Win32DialogInternals{
		SpawnWorker: func(title string) Win32DialogWorker { return w },
		CloseThreadWindows: func(id uint32) error {
			select {
			case closes <- id:
			default:
			}
			return nil
		},
		CloseRetry: 5 * time.Millisecond,
	}
}

func TestResolvesTheSelectedPathAndCancellation(t *testing.T) {
	w := newFakeWorker()
	picked := `C:\picked`
	w.send(Win32DialogWorkerMessage{Kind: "showing", ThreadID: 7})
	w.send(Win32DialogWorkerMessage{Kind: "done", Path: &picked})
	if got, err := PickWin32Directory(context.Background(), internalsFor(w, nil)); err != nil || deref(got) != picked {
		t.Fatal(deref(got), err)
	}
	w = newFakeWorker()
	w.send(Win32DialogWorkerMessage{Kind: "done"})
	if got, err := PickWin32Directory(context.Background(), internalsFor(w, nil)); err != nil || got != nil {
		t.Fatal(deref(got), err)
	}
}

func TestRejectsOnFailureCrashAndSilentExit(t *testing.T) {
	w := newFakeWorker()
	w.send(Win32DialogWorkerMessage{Kind: "error", Message: "CoCreateInstance failed"})
	if _, err := PickWin32Directory(context.Background(), internalsFor(w, nil)); err == nil || err.Error() != "win32 folder dialog failed: CoCreateInstance failed" {
		t.Fatal(err)
	}
	w = newFakeWorker()
	w.events <- Win32DialogEvent{Err: errors.New("worker blew up")}
	if _, err := PickWin32Directory(context.Background(), internalsFor(w, nil)); err == nil || err.Error() != "worker blew up" {
		t.Fatal(err)
	}
	w = newFakeWorker()
	w.events <- Win32DialogEvent{Exit: true}
	if _, err := PickWin32Directory(context.Background(), internalsFor(w, nil)); err == nil || !strings.Contains(err.Error(), "exited before reporting a result") {
		t.Fatal(err)
	}
}

func TestThrowsImmediatelyOnAnAlreadyCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	spawned := false
	_, err := PickWin32Directory(ctx, Win32DialogInternals{SpawnWorker: func(string) Win32DialogWorker { spawned = true; return newFakeWorker() }})
	if err == nil || err.Error() != "native directory picker aborted" || spawned {
		t.Fatal(err)
	}
}

func TestServicesAnAbortByClosingTheDialogThreadWindows(t *testing.T) {
	w := newFakeWorker()
	closes := make(chan uint32, 1)
	ctx, cancel := context.WithCancel(context.Background())
	w.send(Win32DialogWorkerMessage{Kind: "showing", ThreadID: 99})
	result := make(chan error, 1)
	go func() { _, err := PickWin32Directory(ctx, internalsFor(w, closes)); result <- err }()
	time.Sleep(10 * time.Millisecond)
	cancel()
	if id := <-closes; id != 99 {
		t.Fatal(id)
	}
	w.send(Win32DialogWorkerMessage{Kind: "done"})
	if err := <-result; err == nil || err.Error() != "native directory picker aborted" {
		t.Fatal(err)
	}
}

// A late exit after the result settled is inert: the call settled once.
func TestSettlesOnceAndIgnoresALateExit(t *testing.T) {
	w := newFakeWorker()
	picked := `C:\picked`
	w.send(Win32DialogWorkerMessage{Kind: "showing", ThreadID: 3})
	w.send(Win32DialogWorkerMessage{Kind: "done", Path: &picked})
	if got, err := PickWin32Directory(context.Background(), internalsFor(w, nil)); err != nil || deref(got) != picked {
		t.Fatal(deref(got), err)
	}
	// The worker exits afterwards; nothing observes it any more.
	w.events <- Win32DialogEvent{Exit: true}
	select {
	case <-w.killed:
		t.Fatal("a settled call was killed")
	case <-time.After(20 * time.Millisecond):
	}
}

// An abort that arrives before the showing notice still starts the close
// service once that notice arrives.
func TestStartsTheCloseServiceOnTheShowingNoticeWhenTheAbortCameFirst(t *testing.T) {
	w := newFakeWorker()
	closes := make(chan uint32, 2)
	internals := internalsFor(w, closes)
	spawned := make(chan struct{})
	internals.SpawnWorker = func(string) Win32DialogWorker { close(spawned); return w }
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { _, err := PickWin32Directory(ctx, internals); result <- err }()
	<-spawned
	cancel()
	time.Sleep(10 * time.Millisecond)
	w.send(Win32DialogWorkerMessage{Kind: "showing", ThreadID: 41})
	select {
	case id := <-closes:
		if id != 41 {
			t.Fatal(id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no close")
	}
	w.send(Win32DialogWorkerMessage{Kind: "done"})
	if err := <-result; err == nil || err.Error() != "native directory picker aborted" {
		t.Fatal(err)
	}
}

// A worker that never reports showing after an abort is killed once the close
// budget is spent.
func TestKillsAWorkerThatNeverReportsShowingAfterAnAbort(t *testing.T) {
	w := newFakeWorker()
	internals := internalsFor(w, make(chan uint32, 1))
	internals.CloseRetry = time.Millisecond
	spawned := make(chan struct{})
	internals.SpawnWorker = func(string) Win32DialogWorker { close(spawned); return w }
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { _, err := PickWin32Directory(ctx, internals); result <- err }()
	<-spawned
	cancel()
	if err := <-result; err == nil || !strings.Contains(err.Error(), "dialog unresponsive; worker killed") {
		t.Fatal(err)
	}
	<-w.killed
}

func TestKillsAnUnresponsiveWorkerAfterTheCloseBudget(t *testing.T) {
	w := newFakeWorker()
	internals := internalsFor(w, make(chan uint32, 1))
	internals.CloseRetry = time.Millisecond
	spawned := make(chan struct{})
	internals.SpawnWorker = func(string) Win32DialogWorker { close(spawned); return w }
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { _, err := PickWin32Directory(ctx, internals); result <- err }()
	<-spawned
	cancel()
	if err := <-result; err == nil || !strings.Contains(err.Error(), "dialog unresponsive; worker killed") {
		t.Fatal(err)
	}
	<-w.killed
}
