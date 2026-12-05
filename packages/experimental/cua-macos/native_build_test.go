// Port of DSH packages/experimental/cua-macos/tests/native-build.spec.ts:
// managed application preparation and installed receipt validation.

package cuamacos

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

func mustDo(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// textReader is one retained collected stream.
type textReader string

func (r textReader) ReadFromByte(int64) subprocess.OutputRead {
	return subprocess.OutputRead{Text: string(r), NextOffset: int64(len(r))}
}

// fakeHandle is a managed process whose outcome, range and diagnostics are
// scripted by the test.
type fakeHandle struct {
	collected   subprocess.CollectedOutputs
	done        func() (subprocess.Outcome, error)
	waitForExit func() (bool, error)
	terminate   func()

	once       sync.Once
	settled    chan struct{}
	outcome    subprocess.Outcome
	err        error
	terminated atomic.Int32
	waited     atomic.Int32
}

func newFakeHandle() *fakeHandle {
	return &fakeHandle{settled: make(chan struct{})}
}

func (h *fakeHandle) Stdin() io.WriteCloser                  { return nil }
func (h *fakeHandle) Stdout() io.ReadCloser                  { return nil }
func (h *fakeHandle) Stderr() io.ReadCloser                  { return nil }
func (h *fakeHandle) Control() io.ReadWriteCloser            { return nil }
func (h *fakeHandle) Collected() subprocess.CollectedOutputs { return h.collected }
func (h *fakeHandle) Settled() <-chan struct{}               { return h.settled }
func (h *fakeHandle) Done() (subprocess.Outcome, error) {
	h.start()
	<-h.settled
	return h.outcome, h.err
}
func (h *fakeHandle) start() {
	h.once.Do(func() {
		go func() {
			if h.done != nil {
				h.outcome, h.err = h.done()
			} else {
				h.outcome = exitOutcome(0)
			}
			close(h.settled)
		}()
	})
}
func (h *fakeHandle) Terminate() {
	h.terminated.Add(1)
	if h.terminate != nil {
		h.terminate()
	}
}
func (h *fakeHandle) WaitForExit(context.Context) (bool, error) {
	h.waited.Add(1)
	if h.waitForExit != nil {
		return h.waitForExit()
	}
	return true, nil
}

func exitOutcome(code int) subprocess.Outcome { return subprocess.Outcome{ExitCode: &code} }

// fakeRuntime is a subprocess service whose Spawn is scripted.
type fakeRuntime struct {
	mu    sync.Mutex
	specs []subprocess.SpawnSpec
	spawn func(subprocess.SpawnSpec) *fakeHandle
}

func (r *fakeRuntime) ResolveExecutable(context.Context, string, map[string]string) (string, error) {
	return "", errors.New("unsupported")
}
func (r *fakeRuntime) TerminalEnvironment(context.Context) (subprocess.TerminalEnvironment, error) {
	return subprocess.TerminalEnvironment{}, errors.New("unsupported")
}
func (r *fakeRuntime) SpawnTerminal(subprocess.TerminalSpawnSpec) (subprocess.TerminalHandle, error) {
	return nil, errors.New("unsupported")
}
func (r *fakeRuntime) Spawn(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
	r.mu.Lock()
	r.specs = append(r.specs, spec)
	r.mu.Unlock()
	handle := r.spawn(spec)
	handle.start()
	return handle, nil
}
func (r *fakeRuntime) calls() []subprocess.SpawnSpec {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]subprocess.SpawnSpec(nil), r.specs...)
}

// publish writes one immutable application generation and selects it.
func publish(t *testing.T, directory string, content []byte, variant string) string {
	t.Helper()
	sum := sha256.Sum256(content)
	bundle := hex.EncodeToString(sum[:])
	application := "DSH Computer Use.app"
	if variant == "dev" {
		application = "DSH Computer Use Dev.app"
	}
	executable := filepath.Join(directory, bundle, application, "Contents", "MacOS", "dsh-cua-native")
	if err := os.MkdirAll(filepath.Dir(executable), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(executable, content, 0o755); err != nil {
		t.Fatal(err)
	}
	receipt, _ := json.Marshal(map[string]string{"bundle": bundle})
	if err := os.WriteFile(filepath.Join(directory, "current.json"), receipt, 0o644); err != nil {
		t.Fatal(err)
	}
	return executable
}

type buildFixture struct {
	t          *testing.T
	root       string
	spec       NativeBuildSpec
	directory  string
	runtime    *fakeRuntime
	cancel     context.CancelFunc
	mu         sync.Mutex
	output     []byte
	outcome    subprocess.Outcome
	beforeExit func()
	waitResult func() (bool, error)
	terminates atomic.Int32
	waits      atomic.Int32
}

func newBuildFixture(t *testing.T, diagnostics bool) *buildFixture {
	t.Helper()
	root := t.TempDir()
	packageRoot := filepath.Join(root, "packages", "experimental", "cua-macos")
	if err := os.MkdirAll(filepath.Join(packageRoot, "native"), 0o755); err != nil {
		t.Fatal(err)
	}
	signal, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	f := &buildFixture{t: t, root: root, cancel: cancel, output: []byte("signed application executable"), outcome: exitOutcome(0),
		directory: filepath.Join(packageRoot, "native", ".build", "prepared", "arm64")}
	f.runtime = &fakeRuntime{spawn: func(spec subprocess.SpawnSpec) *fakeHandle {
		handle := newFakeHandle()
		if diagnostics {
			handle.collected = subprocess.CollectedOutputs{Stdout: textReader("build output"), Stderr: textReader("compiler diagnostic")}
		}
		handle.done = func() (subprocess.Outcome, error) {
			f.mu.Lock()
			before, outcome, output := f.beforeExit, f.outcome, f.output
			f.mu.Unlock()
			if before != nil {
				before()
			}
			if outcome.ExitCode != nil && *outcome.ExitCode == 0 && spec.Signal.Err() == nil {
				index := slices.Index(spec.Argv, "--output-directory")
				publish(t, spec.Argv[index+1], output, "dev")
			}
			return outcome, nil
		}
		handle.terminate = func() { f.terminates.Add(1) }
		handle.waitForExit = func() (bool, error) {
			f.waits.Add(1)
			f.mu.Lock()
			result := f.waitResult
			f.mu.Unlock()
			if result != nil {
				return result()
			}
			return true, nil
		}
		return handle
	}}
	f.spec = NativeBuildSpec{PackageRoot: packageRoot, Architecture: ArchArm64, SourceSigning: SourceSigning{AdHoc: true},
		Subprocess: f.runtime, Signal: signal, TimeoutMs: 60000, GraceMs: 100}
	return f
}

func (f *buildFixture) set(update func(*buildFixture)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	update(f)
}

func readFileBytes(t *testing.T, path string) []byte {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func TestRecognizesOnlyTheRepositoryOwnedPackageLocationAsASourceBuild(t *testing.T) {
	f := newBuildFixture(t, true)
	if source, err := IsSourcePackage(f.spec.PackageRoot); err != nil || source {
		t.Fatal(source, err)
	}
	manifest := filepath.Join(f.root, "package.json")
	for _, value := range []string{`null`, `2`, `{}`, `{"name":"another-project"}`, `{"name":"@deepseek-ai/dsh-root"}`} {
		if err := os.WriteFile(manifest, []byte(value), 0o644); err != nil {
			t.Fatal(err)
		}
		source, err := IsSourcePackage(f.spec.PackageRoot)
		if err != nil || source != (value == `{"name":"@deepseek-ai/dsh-root"}`) {
			t.Fatalf("%s: %v %v", value, source, err)
		}
	}
	if source, _ := IsSourcePackage(filepath.Join(f.root, "node_modules", "@deepseek-ai", "dsh-cua")); source {
		t.Fatal("an installed dependency was recognized as a source build")
	}
	if err := os.WriteFile(manifest, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := IsSourcePackage(f.spec.PackageRoot); err == nil {
		t.Fatal("an invalid manifest was accepted")
	}
}

func TestSelectsTheDarwinApplicationForEachSupportedArchitecture(t *testing.T) {
	for _, architecture := range []string{"arm64", "x64"} {
		if got, err := NativeHostArchitecture("darwin", architecture); err != nil || string(got) != architecture {
			t.Fatal(got, err)
		}
	}
}

func TestRefusesUnsupportedHosts(t *testing.T) {
	for _, host := range [][2]string{{"linux", "arm64"}, {"win32", "x64"}, {"darwin", "ia32"}} {
		if _, err := NativeHostArchitecture(host[0], host[1]); err == nil || !strings.Contains(err.Error(), "requires macOS") {
			t.Fatalf("%v: %v", host, err)
		}
	}
}

func TestBuildsTheDevelopmentVariantAndReturnsItsExecutableOnlyAfterTheManagedBuilderExits(t *testing.T) {
	f := newBuildFixture(t, true)
	path, err := BuildNativeExecutable(f.spec)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(readFileBytes(t, path), f.output) || !strings.Contains(path, filepath.Join("DSH Computer Use Dev.app", "Contents", "MacOS")) {
		t.Fatal(path)
	}
	want := []string{"/usr/bin/xcrun", "python3", filepath.Join(f.spec.PackageRoot, "native", "build_app.py"),
		"--scratch-path", filepath.Join(f.spec.PackageRoot, "native", ".build", "runtime-arm64"),
		"--output-directory", f.directory, "--arch", "arm64", "--variant", "dev", "--identity", "-"}
	if got := f.runtime.calls()[0].Argv; !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	if f.terminates.Load() != 1 || f.waits.Load() != 1 {
		t.Fatal(f.terminates.Load(), f.waits.Load())
	}
}

func TestChecksSourceBuildsOnActivationAndMapsIntelArchitectureToTheCompilerTarget(t *testing.T) {
	f := newBuildFixture(t, true)
	if err := os.WriteFile(filepath.Join(f.root, "package.json"), []byte(`{"name":"@deepseek-ai/dsh-root"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := f.spec
	spec.Architecture = ArchX64
	path, err := PrepareNativeExecutable(spec)
	if err != nil {
		t.Fatal(err)
	}
	argv := f.runtime.calls()[0].Argv
	if !slices.Contains(argv, "x86_64") || !reflect.DeepEqual(argv[len(argv)-2:], []string{"--identity", "-"}) {
		t.Fatal(argv)
	}
	if !strings.Contains(path, filepath.Join("native", ".build", "prepared", "x64")) {
		t.Fatal(path)
	}
}

func TestUsesAConfiguredCertificateInTheSpecifiedKeychain(t *testing.T) {
	keychain := "/keychains/custom.keychain-db"
	f := newBuildFixture(t, true)
	spec := f.spec
	spec.SourceSigning = SourceSigning{Identity: "Apple Development: Example", Keychain: keychain}
	if _, err := BuildNativeExecutable(spec); err != nil {
		t.Fatal(err)
	}
	argv := f.runtime.calls()[0].Argv
	if got := argv[slices.Index(argv, "--identity"):]; !reflect.DeepEqual(got, []string{"--identity", "Apple Development: Example", "--keychain", keychain}) {
		t.Fatal(got)
	}
	if slices.Contains(argv, "--dsh-home") || slices.Contains(argv, "--signing") {
		t.Fatal(argv)
	}
}

func TestIgnoresTheSigningChoiceForAnInstalledApplication(t *testing.T) {
	for name, signing := range map[string]SourceSigning{
		"ad-hoc": {AdHoc: true}, "certificate": {Identity: "Apple Development: Example", Keychain: "/keychains/custom.keychain-db"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newBuildFixture(t, true)
			path := publish(t, filepath.Join(f.spec.PackageRoot, "native", "bin", "darwin-arm64"), f.output, "release")
			spec := f.spec
			spec.SourceSigning = signing
			if got, err := PrepareNativeExecutable(spec); err != nil || got != path {
				t.Fatal(got, err)
			}
			if len(f.runtime.calls()) != 0 {
				t.Fatal("an installed application was rebuilt")
			}
			f.cancel()
			if _, err := PrepareNativeExecutable(f.spec); err == nil {
				t.Fatal("a cancelled preparation returned an executable")
			}
		})
	}
}

func TestReadsAnApplicationThatAnElectronArchiveInstallationKeepsBesideAppAsar(t *testing.T) {
	f := newBuildFixture(t, true)
	archived := filepath.Join(f.root, "Resources", "app.asar", "dsh", "node_modules", "@deepseek-ai", "dsh-cua-macos")
	path := publish(t, filepath.Join(f.root, "Resources", "app.asar.unpacked", "dsh", "node_modules", "@deepseek-ai", "dsh-cua-macos", "native", "bin", "darwin-arm64"), f.output, "release")
	spec := f.spec
	spec.PackageRoot = archived
	if got, err := PrepareNativeExecutable(spec); err != nil || got != path {
		t.Fatal(got, err)
	}
	if len(f.runtime.calls()) != 0 {
		t.Fatal("an installed application was rebuilt")
	}
}

func TestNamesTheExpectedDirectoryWhenAnInstalledPackageCarriesNoHelperApplication(t *testing.T) {
	f := newBuildFixture(t, true)
	installed := filepath.Join(f.root, "node_modules", "@deepseek-ai", "dsh-cua-macos.asar", "package")
	directory := filepath.Join(installed, "native", "bin", "darwin-arm64")
	spec := f.spec
	spec.PackageRoot = installed
	_, err := PrepareNativeExecutable(spec)
	if err == nil || err.Error() != "Computer use helper application is missing from "+directory+"; this installation does not include the signed helper" {
		t.Fatal(err)
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the receipt read failure is not the cause")
	}
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "current.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	var syntax *json.SyntaxError
	if _, err := PrepareNativeExecutable(spec); !errors.As(err, &syntax) {
		t.Fatalf("%T %v", err, err)
	}
}

func TestRejectsAnInvalidInstalledGeneration(t *testing.T) {
	for _, bundle := range []string{"../outside", "/absolute", "", strings.Repeat("a", 63), strings.Repeat("A", 64)} {
		f := newBuildFixture(t, true)
		if err := os.MkdirAll(f.directory, 0o755); err != nil {
			t.Fatal(err)
		}
		receipt, _ := json.Marshal(map[string]string{"bundle": bundle})
		if err := os.WriteFile(filepath.Join(f.directory, "current.json"), receipt, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := NativeExecutablePath(f.directory, "dev"); err == nil {
			t.Fatalf("%q was accepted", bundle)
		}
	}
}

// Go-only: the receipt is strict and reports DSH's zod issue text.
func TestRejectsAReceiptWithUnknownMembers(t *testing.T) {
	f := newBuildFixture(t, true)
	publish(t, f.directory, f.output, "dev")
	receipt := `{"bundle":"` + strings.Repeat("a", 64) + `","extra":true}`
	if err := os.WriteFile(filepath.Join(f.directory, "current.json"), []byte(receipt), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NativeExecutablePath(f.directory, "dev"); err == nil || !strings.Contains(err.Error(), `"code": "unrecognized_keys"`) {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.directory, "current.json"), []byte(`{"bundle":"x"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NativeExecutablePath(f.directory, "dev"); err == nil || !strings.Contains(err.Error(), "Invalid string: must match pattern /^[a-f0-9]{64}$/") {
		t.Fatal(err)
	}
}

func TestRefusesAMissingExecutableSelectedByAnOtherwiseValidReceipt(t *testing.T) {
	f := newBuildFixture(t, true)
	path := publish(t, f.directory, f.output, "dev")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := NativeExecutablePath(f.directory, "dev"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestRefusesAReleaseNamedApplicationSelectedByADevelopmentReceipt(t *testing.T) {
	f := newBuildFixture(t, true)
	publish(t, f.directory, f.output, "release")
	if _, err := NativeExecutablePath(f.directory, "dev"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestPreservesThePreviousGenerationWhenPreparationFailsAndReportsDiagnostics(t *testing.T) {
	f := newBuildFixture(t, true)
	path, err := BuildNativeExecutable(f.spec)
	if err != nil {
		t.Fatal(err)
	}
	f.set(func(f *buildFixture) { f.outcome = exitOutcome(1) })
	if _, err := BuildNativeExecutable(f.spec); err == nil || !strings.Contains(err.Error(), "compiler diagnostic") {
		t.Fatal(err)
	}
	if current, err := NativeExecutablePath(f.directory, "dev"); err != nil || current != path {
		t.Fatal(current, err)
	}
	f.set(func(f *buildFixture) { f.outcome = subprocess.Outcome{Signal: "SIGTERM"} })
	if _, err := BuildNativeExecutable(f.spec); err == nil || !strings.Contains(err.Error(), "SIGTERM") {
		t.Fatal(err)
	}
}

func TestAwaitsCleanupAndRefusesAResultAfterCancellation(t *testing.T) {
	f := newBuildFixture(t, true)
	f.set(func(f *buildFixture) { f.beforeExit = f.cancel })
	if _, err := BuildNativeExecutable(f.spec); err == nil {
		t.Fatal("a cancelled build returned an executable")
	}
	if f.waits.Load() != 1 {
		t.Fatal(f.waits.Load())
	}
	if _, err := os.Stat(filepath.Join(f.directory, "current.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err := BuildNativeExecutable(f.spec); err == nil {
		t.Fatal("a cancelled preparation started again")
	}
	if len(f.runtime.calls()) != 1 {
		t.Fatal(len(f.runtime.calls()))
	}
}

func TestReportsFailedBuilderRangeObservationBeforeReturningAnExecutable(t *testing.T) {
	f := newBuildFixture(t, true)
	f.set(func(f *buildFixture) {
		f.waitResult = func() (bool, error) { return false, errors.New("compiler range observation failed") }
	})
	if _, err := BuildNativeExecutable(f.spec); err == nil || !strings.Contains(err.Error(), "compiler range observation failed") {
		t.Fatal(err)
	}
}

func TestRejectsABuilderWhoseManagedProcessRangeRemainsOccupied(t *testing.T) {
	f := newBuildFixture(t, true)
	f.set(func(f *buildFixture) { f.waitResult = func() (bool, error) { return false, nil } })
	if _, err := BuildNativeExecutable(f.spec); err == nil || !strings.Contains(err.Error(), "did not release its managed process range") {
		t.Fatal(err)
	}
}

func TestSerializesBuildsAndCancelsACompetingPreparationBeforeStartingIt(t *testing.T) {
	f := newBuildFixture(t, true)
	release := make(chan struct{})
	entered := make(chan struct{})
	var once sync.Once
	f.set(func(f *buildFixture) {
		f.beforeExit = func() {
			once.Do(func() { close(entered) })
			<-release
		}
	})
	first := make(chan error, 1)
	go func() {
		_, err := BuildNativeExecutable(f.spec)
		first <- err
	}()
	<-entered
	competing, cancel := context.WithCancel(context.Background())
	spec := f.spec
	spec.Signal = competing
	second := make(chan error, 1)
	go func() {
		_, err := BuildNativeExecutable(spec)
		second <- err
	}()
	cancel()
	err := <-second
	close(release)
	if err == nil {
		t.Fatal("the competing preparation returned an executable")
	}
	if len(f.runtime.calls()) != 1 {
		t.Fatal(len(f.runtime.calls()))
	}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
}

func TestReportsAnUnsuccessfulBuilderWithoutCollectedDiagnostics(t *testing.T) {
	f := newBuildFixture(t, false)
	f.set(func(f *buildFixture) { f.outcome = exitOutcome(2) })
	if _, err := BuildNativeExecutable(f.spec); err == nil || !strings.Contains(err.Error(), "preparation failed (2, null)") {
		t.Fatal(err)
	}
}

func TestRetainsAnEarlierGenerationWhenTheBuilderSelectsANewOne(t *testing.T) {
	f := newBuildFixture(t, true)
	first, err := BuildNativeExecutable(f.spec)
	if err != nil {
		t.Fatal(err)
	}
	original := f.output
	f.set(func(f *buildFixture) { f.output = []byte("new signed executable") })
	second, err := BuildNativeExecutable(f.spec)
	if err != nil {
		t.Fatal(err)
	}
	if second == first || !bytes.Equal(readFileBytes(t, first), original) {
		t.Fatal(first, second)
	}
}
