// The one-shot runner's command line, JSON projection bounds, and the process
// smoke: this test binary re-executed as the headless host, fed a task on stdin,
// checked for the answer on stdout and the exit code.

package headless

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
	agentdefaultmodel "github.com/zeokeel/zeokeel/packages/core/agent-default-model"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionpersistencejsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

const (
	smokeEnv     = "ZEOKEEL_HEADLESS_SMOKE"
	smokeTaskEnv = "ZEOKEEL_HEADLESS_SMOKE_TASK"
	smokeJSONEnv = "ZEOKEEL_HEADLESS_SMOKE_JSON"
)

// TestMain serves as the headless host when re-executed by the smoke test.
func TestMain(m *testing.M) {
	if os.Getenv(smokeEnv) == "1" {
		runSmokeHost()
		return
	}
	os.Exit(m.Run())
}

// runSmokeHost builds a real tree (scripted model, real loop, JSONL persistence)
// and runs the one-shot runner over the process stdio.
func runSmokeHost() {
	root := cordis.Root()
	defer func() { _ = root.DisposeAll() }()
	if err := agentlooptestkit.MountDependencies(root, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		panic(err)
	}
	if _, err := agentlooptestkit.MountHarness(root); err != nil {
		panic(err)
	}
	adapter := agentlooptestkit.NewMockAdapter(agentlooptestkit.ChunksEntry(
		agentlooptestkit.TextResponse("headless answer")))
	runtime, _ := cordis.Get(root, llm.Key)
	if _, err := runtime.RegisterAdapter(root, []string{"mock"}, adapter); err != nil {
		panic(err)
	}
	if _, err := root.Plugin(&agentdefaultmodel.Plugin{}, map[string]any{"provider": "mock", "model": "mock"}); err != nil {
		panic(err)
	}
	// The session root is private to this smoke process: pointing it at the shared
	// os.TempDir() makes the persistence catalog adopt every foreign directory
	// there as a project directory, so a concurrent test's transient temp dir
	// (t.TempDir()/MkdirTemp under the same TMPDIR) makes the child fail with
	// `open <TMPDIR>/<dir>: no such file or directory`.
	sessionRoot, err := os.MkdirTemp("", "headless-smoke-sessions-")
	if err != nil {
		panic(err)
	}
	if _, err := root.Plugin(&sessionpersistencejsonl.Plugin{}, map[string]any{
		"root": sessionRoot, "compression": "none",
	}); err != nil {
		panic(err)
	}
	streams := IO{Stdout: os.Stdout, Stderr: os.Stderr, ReadIn: func() (string, error) {
		data, err := io.ReadAll(os.Stdin)
		return string(data), err
	}, Exit: os.Exit}
	config := Config{Task: os.Getenv(smokeTaskEnv), JSON: os.Getenv(smokeJSONEnv) == "1"}
	// The runner's plugin wrapper installs the launcher exit; running the driver
	// directly keeps the smoke deterministic.
	// os.Exit skips deferred cleanups, so the private session root goes away
	// explicitly on both exits.
	if err := runOnce(root, config, streams); err != nil {
		_ = os.RemoveAll(sessionRoot)
		fail(streams, err, config.JSON)
	}
	_ = os.RemoveAll(sessionRoot)
	os.Exit(0)
}

func TestProcessSmokeAnswersOneTask(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(executable)
	command.Env = append(os.Environ(), smokeEnv+"=1", smokeTaskEnv+"=read the tests")
	command.Stdin = strings.NewReader("")
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	err = command.Run()
	if err != nil {
		t.Fatalf("exit: %v\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
	}
	if stdout.String() != "headless answer\n" {
		t.Fatalf("stdout = %q", stdout.String())
	}
	if strings.Contains(stderr.String(), "dsh:") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestProcessSmokeJSONStream(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(executable)
	command.Env = append(os.Environ(), smokeEnv+"=1", smokeTaskEnv+"=read the tests", smokeJSONEnv+"=1")
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		t.Fatalf("exit: %v\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) < 3 {
		t.Fatalf("lines = %v", lines)
	}
	var session struct {
		Type      string `json:"type"`
		SessionID string `json:"sessionId"`
		Cwd       string `json:"cwd"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &session); err != nil || session.Type != "session" || session.SessionID == "" {
		t.Fatalf("first line = %s (%v)", lines[0], err)
	}
	var final struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &final); err != nil || final.Type != "final" {
		t.Fatalf("last line = %s (%v)", lines[len(lines)-1], err)
	}
	if final.Text != "headless answer" {
		t.Fatalf("final text = %q", final.Text)
	}
	sawChunk := false
	for _, line := range lines {
		var event struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal([]byte(line), &event) == nil && event.Type == "text" && event.Text != "" {
			sawChunk = true
		}
	}
	if !sawChunk {
		t.Fatalf("no text event in %v", lines)
	}
}

// --- command line -------------------------------------------------------

type parseHarness struct {
	exit  []int
	stdin bool
}

func mountStartup(t *testing.T, args []string, stdinIsTTY bool) (cordis.Context, *parseHarness) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	harness := &parseHarness{stdin: stdinIsTTY}
	if err := cmdline.ProvideCmdline(root, cmdline.CmdlineHost{
		Args: args, Exit: func(code int) { harness.exit = append(harness.exit, code) },
	}); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	restore := cmdline.SetInternals(cmdline.Streams{Stdin: appStdin{}, Stdout: &stdout, Stderr: &stderr})
	t.Cleanup(restore)
	if _, err := root.Plugin(&StartupPlugin{Hooks: &StartupHooks{
		StdinIsTTY: func() bool { return stdinIsTTY }, Stdout: &stdout,
	}}, nil); err != nil {
		t.Fatal(err)
	}
	return root, harness
}

type appStdin struct{}

func (appStdin) ReadableEnded() bool   { return false }
func (appStdin) OnceEnd(func()) func() { return func() {} }

func TestStartupParsesTheTaskAndOptions(t *testing.T) {
	root, _ := mountStartup(t, []string{"--json", "--session-id", "s-1", "--permission-mode", "workspace-write",
		"--approval-policy", "never", "--add-dir", "/repo/.git", "--add-dir", "/repo/.git", "run", "the", "tests"}, false)
	values, ok := cordis.Get(root, StartupKey)
	if !ok || values == nil {
		t.Fatal("headlessStartup was not provided")
	}
	if values.Task != "run the tests" || !values.JSON || values.SessionID != "s-1" ||
		values.PermissionMode != "workspace-write" || string(values.ApprovalPolicy) != "never" {
		t.Fatalf("values = %+v", values)
	}
	if len(values.AdditionalWritableRoots) != 1 || values.AdditionalWritableRoots[0] != "/repo/.git" {
		t.Fatalf("add-dir = %v", values.AdditionalWritableRoots)
	}
}

func TestStartupRejectsInvalidInvocations(t *testing.T) {
	cases := [][]string{
		{"--nope"},
		{"--session-id"},
		{"-", "task"},
		{"   "},
		{"--session-id", "   "},
		{"--permission-mode", "  "},
		{"--add-dir", "relative"},
		{"--approval-policy", "maybe"},
	}
	for _, args := range cases {
		root, harness := mountStartup(t, args, false)
		if _, ok := cordis.Get(root, StartupKey); ok {
			t.Fatalf("%v provided startup", args)
		}
		if len(harness.exit) != 1 || harness.exit[0] != 1 {
			t.Fatalf("%v exit = %v", args, harness.exit)
		}
	}
}

func TestStartupHelpAndTTYTaskRequirement(t *testing.T) {
	root, harness := mountStartup(t, []string{"--help"}, false)
	if _, ok := cordis.Get(root, StartupKey); ok {
		t.Fatal("help provided startup")
	}
	if len(harness.exit) != 1 || harness.exit[0] != 0 {
		t.Fatalf("help exit = %v", harness.exit)
	}
	// A missing task on an interactive stdin is a usage error.
	root, harness = mountStartup(t, nil, true)
	if _, ok := cordis.Get(root, StartupKey); ok {
		t.Fatal("TTY without a task provided startup")
	}
	if len(harness.exit) != 1 || harness.exit[0] != 1 {
		t.Fatalf("tty exit = %v", harness.exit)
	}
	// A missing task on a piped stdin reads the task later, so startup is valid.
	root, _ = mountStartup(t, nil, false)
	if values, ok := cordis.Get(root, StartupKey); !ok || values.Task != "" {
		t.Fatalf("piped startup = %+v", values)
	}
}

func TestJSONFlagScanSkipsOptionOperands(t *testing.T) {
	cases := map[string]bool{
		"--json":                     true,
		"--session-id --json":        false,
		"--add-dir --json task":      false,
		"--json --add-dir /tmp":      true,
		"-- task --json":             false,
		"--permission-mode x --json": true,
	}
	for argv, want := range cases {
		if got := jsonFlagRequested(strings.Fields(argv)); got != want {
			t.Fatalf("jsonFlagRequested(%q) = %v, want %v", argv, got, want)
		}
	}
}

// --- JSON projection bounds --------------------------------------------

func TestBoundJSONLineTruncatesStrings(t *testing.T) {
	line := BoundJSONLine(map[string]any{"type": "text", "text": strings.Repeat("a", 64)}, 16, 0)
	var decoded struct {
		Type      string `json:"type"`
		Text      string `json:"text"`
		Truncated bool   `json:"truncated"`
	}
	if err := json.Unmarshal([]byte(line), &decoded); err != nil {
		t.Fatal(err)
	}
	if !decoded.Truncated || len(decoded.Text) != 16 {
		t.Fatalf("decoded = %+v", decoded)
	}
}

func TestBoundJSONLineDropsStructuredFieldsWhenTooLong(t *testing.T) {
	line := BoundJSONLine(map[string]any{
		"type": "tool_call", "callId": "c1",
		"input": map[string]any{"blob": strings.Repeat("b", 512)},
	}, 512, 128)
	var decoded map[string]any
	if err := json.Unmarshal([]byte(line), &decoded); err != nil {
		t.Fatal(err)
	}
	if _, present := decoded["input"]; present {
		t.Fatalf("structured field survived: %s", line)
	}
	if decoded["type"] != "tool_call" || decoded["truncated"] != true {
		t.Fatalf("decoded = %v", decoded)
	}
	// When even the scalars are too long, only type and truncated survive.
	short := BoundJSONLine(map[string]any{"type": "tool_call", "text": strings.Repeat("c", 512)}, 512, 32)
	var minimal map[string]any
	if err := json.Unmarshal([]byte(short), &minimal); err != nil {
		t.Fatal(err)
	}
	if len(minimal) != 2 || minimal["type"] != "tool_call" || minimal["truncated"] != true {
		t.Fatalf("minimal = %v", minimal)
	}
}

func TestParseArgumentsKeepsInvalidJSONAsText(t *testing.T) {
	if parsed, ok := parseArguments("").(map[string]any); !ok || len(parsed) != 0 {
		t.Fatalf("empty = %#v", parseArguments(""))
	}
	if parsed, ok := parseArguments(`{"a":1}`).(map[string]any); !ok || parsed["a"] == nil {
		t.Fatalf("object = %#v", parseArguments(`{"a":1}`))
	}
	if got := parseArguments("{not json"); got != "{not json" {
		t.Fatalf("invalid = %#v", got)
	}
	if got := parseArguments(`{"a":1e400}`); got != `{"a":1e400}` {
		t.Fatalf("non-finite = %#v", got)
	}
}

func TestRowsDescribeThePatch(t *testing.T) {
	if len(Rows) != 2 || Rows[0].Name != StartupRow || Rows[1].Name != PackageName {
		t.Fatalf("rows = %v", Rows)
	}
	if PersonaPrefix != "You are a coding agent powered by the {{model}} model." {
		t.Fatalf("persona prefix = %q", PersonaPrefix)
	}
	if DefaultPermissionMode != "workspace-write" || PermissionModeEnv != "DSH_PERMISSION_MODE" {
		t.Fatal("sandbox constants drifted")
	}
	// The published patch (when installed) must mention every row this bundle
	// inserts and every base row it disables.
	_, file, _, _ := runtime.Caller(0)
	patch := filepath.Join(filepath.Dir(file), "..", "..", "..", "frontend", "node_modules",
		"@deepseek-ai", "dsh-headless", "cordis.patch.yml")
	text, err := os.ReadFile(patch)
	if err != nil {
		t.Skipf("published DSH packages are not installed at %s", patch)
	}
	for _, row := range Rows {
		if !strings.Contains(string(text), "name: '"+row.Name+"'") {
			t.Fatalf("patch does not insert %s", row.Name)
		}
	}
	for _, row := range DisabledRows {
		if !strings.Contains(string(text), "- id: "+row.ID) {
			t.Fatalf("patch does not mention %s", row.ID)
		}
	}
}
