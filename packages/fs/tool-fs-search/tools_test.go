// Port of DSH packages/fs/tool-fs-search/tests/tools.spec.ts (consumer
// surface over a FAKE subprocess service and a FAKE spill backend) and
// tests/rg-path.spec.ts.

package toolfssearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/scope"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

type obj = map[string]any

func names(definitions []*tools.ToolDefinition) []string {
	out := make([]string, len(definitions))
	for index, definition := range definitions {
		out[index] = definition.Name
	}
	slices.Sort(out)
	return out
}

func renderPrompt(t *testing.T, prompt *systemprompt.SystemPrompt, key scope.ScopeKey) string {
	t.Helper()
	assembly, err := prompt.Assemble(context.Background(), &systemprompt.AssembleContext{Scope: key})
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := systemprompt.RenderPrompt(assembly)
	if err != nil {
		t.Fatal(err)
	}
	return rendered
}

func getTool(t *testing.T, f *fixture, name string) *tools.ToolDefinition {
	t.Helper()
	definition, err := f.svc.Get(name, nil)
	if err != nil {
		t.Fatal(err)
	}
	return definition
}

// --- registration ---

func TestRegistersGlobAndGrepWithTheirPromptSections(t *testing.T) {
	f := setup(t, setupOptions{})
	if len(f.subprocess.spawnList()) != 0 {
		t.Fatal("load-time spawn")
	}
	all, _ := f.svc.GetAll(nil)
	if got := names(all); !reflect.DeepEqual(got, []string{"glob", "grep"}) {
		t.Fatal(got)
	}
	prompt := renderPrompt(t, f.prompt, nil)
	if !strings.Contains(prompt, "Use the glob tool") || !strings.Contains(prompt, "Use the grep tool") {
		t.Fatal(prompt)
	}
	if !strings.Contains(getTool(t, f, "glob").Description, "sampled across top-level entries") {
		t.Fatal(getTool(t, f, "glob").Description)
	}
}

func TestDeclaresGlobAndGrepParallelSafe(t *testing.T) {
	f := setup(t, setupOptions{})
	if !getTool(t, f, "glob").IsConcurrencySafe(json.RawMessage(`{"pattern":"*.ts"}`)) || !getTool(t, f, "grep").IsConcurrencySafe(json.RawMessage(`{"pattern":"x"}`)) {
		t.Fatal("not parallel-safe")
	}
}

func TestStaysPendingUntilSubprocessExists(t *testing.T) {
	ctx := baseContext(t)
	if _, err := ctx.Plugin(&testPlugin{}, obj{"sampleOverCapGlobResults": true}); err != nil {
		t.Fatal(err)
	}
	svc, _ := cordis.Get(ctx, tools.Key)
	if all, _ := svc.GetAll(nil); len(all) != 0 {
		t.Fatal(names(all))
	}
}

func TestUnregistersEverythingOnFiberDisposal(t *testing.T) {
	f := setup(t, setupOptions{})
	if all, _ := f.svc.GetAll(nil); len(all) != 2 {
		t.Fatal(names(all))
	}
	if err := f.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if all, _ := f.svc.GetAll(nil); len(all) != 0 {
		t.Fatal(names(all))
	}
	assembly, err := f.prompt.Assemble(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, section := range assembly.Sections {
		if !section.Retire && (section.Name == "tool:glob" || section.Name == "tool:grep") {
			t.Fatal(section.Name)
		}
	}
}

func TestAttachesTheConfiguredTimeout(t *testing.T) {
	f := setup(t, setupOptions{config: obj{"timeoutMs": 5000}})
	if getTool(t, f, "glob").TimeoutMs != 5000 || getTool(t, f, "grep").TimeoutMs != 5000 {
		t.Fatal("timeout")
	}
	d := setup(t, setupOptions{})
	if getTool(t, d, "glob").TimeoutMs != 30_000 || getTool(t, d, "grep").TimeoutMs != 30_000 {
		t.Fatal("default timeout")
	}
}

func TestDescribesTheModificationTimeHeadWhenSamplingIsDisabled(t *testing.T) {
	f := setup(t, setupOptions{config: obj{"sampleOverCapGlobResults": false}})
	description := getTool(t, f, "glob").Description
	if !strings.Contains(description, "Returns up to 100 paths in modification-time order; a larger result keeps the first paths") || strings.Contains(description, "sampled across top-level entries") {
		t.Fatal(description)
	}
}

// --- config validation ---

func TestRequiresAnExplicitOverCapGlobSamplingChoice(t *testing.T) {
	ctx := baseContext(t)
	mustMount(t, ctx, &providePlugin[subprocess.Runtime]{name: "fake-subprocess", key: subprocess.Key, value: &fakeSubprocess{}}, nil)
	if _, err := mount(t, ctx, &testPlugin{}, obj{}); err == nil || !strings.Contains(err.Error(), "sampleOverCapGlobResults") {
		t.Fatal(err)
	}
}

func TestRejectsNonPositiveOrFractionalCapsAtLoad(t *testing.T) {
	for _, c := range []struct {
		name  string
		value any
	}{
		{"globMaxResults", 0}, {"grepMaxMatches", -1}, {"grepMaxLineBytes", 1.5}, {"rawOutputMaxBytes", 0},
		{"graceMs", 0}, {"stderrMaxBytes", -1}, {"timeoutMs", -100},
	} {
		ctx := baseContext(t)
		mustMount(t, ctx, &providePlugin[subprocess.Runtime]{name: "fake-subprocess", key: subprocess.Key, value: &fakeSubprocess{}}, nil)
		_, err := mount(t, ctx, &testPlugin{}, obj{"sampleOverCapGlobResults": true, c.name: c.value})
		if err == nil || !strings.Contains(err.Error(), "tool-fs-search: "+c.name+" must be a positive integer") {
			t.Fatal(c.name, err)
		}
	}
	ctx := baseContext(t)
	mustMount(t, ctx, &providePlugin[subprocess.Runtime]{name: "fake-subprocess", key: subprocess.Key, value: &fakeSubprocess{}}, nil)
	_, err := mount(t, ctx, &testPlugin{}, obj{"sampleOverCapGlobResults": true, "graceMs": timeout.MaxTimerDelayMs + 1})
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("tool-fs-search: graceMs must be no greater than %d", timeout.MaxTimerDelayMs)) {
		t.Fatal(err)
	}
}

// --- command construction ---

var vcsExcludes = []string{
	"--glob=!**/.git", "--glob=!**/.git/**",
	"--glob=!**/.svn", "--glob=!**/.svn/**",
	"--glob=!**/.hg", "--glob=!**/.hg/**",
	"--glob=!**/.bzr", "--glob=!**/.bzr/**",
	"--glob=!**/.jj", "--glob=!**/.jj/**",
	"--glob=!**/.sl", "--glob=!**/.sl/**",
}

func strp(value string) *string { return &value }

func TestBuildsGlobAndGrepArgv(t *testing.T) {
	want := append([]string{"--files", "--glob=**/*.ts", "--sort=modified", "--no-ignore", "--hidden"}, vcsExcludes...)
	if got := BuildGlobCommand(GlobInput{Pattern: "**/*.ts"}); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	want = append(append([]string{"--files", "--glob=*.md", "--sort=modified", "--no-ignore", "--hidden"}, vcsExcludes...), "--", "docs dir")
	if got := BuildGlobCommand(GlobInput{Pattern: "*.md", Path: strp("docs dir")}); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	if got := BuildGrepCommand(GrepInput{Pattern: "foo.*bar"}); !reflect.DeepEqual(got, []string{"--json", "--regexp=foo.*bar"}) {
		t.Fatal(got)
	}
	if got := BuildGrepCommand(GrepInput{Pattern: "x", Path: strp("-leading-dash"), Include: strp("*.{ts,tsx}")}); !reflect.DeepEqual(got, []string{"--json", "--regexp=x", "--glob=*.{ts,tsx}", "--", "-leading-dash"}) {
		t.Fatal(got)
	}
	for _, raw := range []string{"$(rm -rf /)", "`touch pwned`", `say "hi there"`, "it's", "a\nb", "--flag", "*?[a-z]{x,y}"} {
		if got := BuildGrepCommand(GrepInput{Pattern: raw}); !reflect.DeepEqual(got, []string{"--json", "--regexp=" + raw}) {
			t.Fatal(got)
		}
		if got := BuildGlobCommand(GlobInput{Pattern: raw})[1]; got != "--glob="+raw {
			t.Fatal(got)
		}
	}
}

// --- workdir derivation and signal forwarding ---

func TestForwardsTheSessionCwdAsTheSpawnCwd(t *testing.T) {
	f := setup(t, setupOptions{})
	f.subprocess.handler = func(subprocess.SpawnSpec) script { return runResult("a.ts\n") }
	call(t, f.ctx, "glob", obj{"pattern": "*"}, callOptions{agent: agent(t, f.ctx, "/sessions/s1")})
	if got := f.subprocess.spawnList()[0].Cwd; got != "/sessions/s1" {
		t.Fatal(got)
	}
}

func TestDefaultsTheSpawnCwdToTheProcessCwd(t *testing.T) {
	f := setup(t, setupOptions{})
	cwd, _ := os.Getwd()
	f.subprocess.handler = func(subprocess.SpawnSpec) script { return runResult("a.ts\n") }
	call(t, f.ctx, "glob", obj{"pattern": "*"}, callOptions{agent: agent(t, f.ctx, "")})
	call(t, f.ctx, "grep", obj{"pattern": "x"}, callOptions{})
	spawns := f.subprocess.spawnList()
	if spawns[0].Cwd != cwd || spawns[1].Cwd != cwd {
		t.Fatal(spawns[0].Cwd, spawns[1].Cwd)
	}
}

func TestSpawnsPackagedRipgrepWithNoConfigAndBudgetedCollectStreams(t *testing.T) {
	f := setup(t, setupOptions{config: obj{"rawOutputMaxBytes": 1234, "graceMs": 5000, "stderrMaxBytes": 4096}})
	f.subprocess.handler = func(subprocess.SpawnSpec) script { return runResult("", exitCode(intp(1))) }
	call(t, f.ctx, "grep", obj{"pattern": "needle"}, callOptions{})
	spec := f.subprocess.spawnList()[0]
	if !reflect.DeepEqual(spec.Argv, []string{rgPath, "--no-config", "--json", "--regexp=needle"}) {
		t.Fatal(spec.Argv)
	}
	if spec.Stdio.Stdin.Kind != subprocess.StdinIgnore || !spec.Stdio.Stdout.IsCollect() || spec.Stdio.Stdout.Collect.MaxBytes != 1234 ||
		spec.Stdio.Stdout.Collect.Spill != nil || spec.Stdio.Stderr.Collect.MaxBytes != 4096 || spec.Stdio.Stderr.Collect.Spill != nil || spec.GraceMs != 5000 {
		t.Fatalf("%+v", spec)
	}
	d := setup(t, setupOptions{})
	d.subprocess.handler = func(subprocess.SpawnSpec) script { return runResult("", exitCode(intp(1))) }
	call(t, d.ctx, "grep", obj{"pattern": "needle"}, callOptions{})
	if spec := d.subprocess.spawnList()[0]; spec.Stdio.Stderr.Collect.MaxBytes != 64*1024 || spec.GraceMs != 3000 {
		t.Fatalf("%+v", spec)
	}
}

func TestForwardsExecSignalIntoTheSpawnSpec(t *testing.T) {
	f := setup(t, setupOptions{})
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	var seen context.Context
	f.subprocess.handler = func(spec subprocess.SpawnSpec) script {
		seen = spec.Signal
		return runResult("")
	}
	result := call(t, f.ctx, "grep", obj{"pattern": "x"}, callOptions{signal: signal})
	if result.IsError || seen == nil {
		t.Fatal(text(result))
	}
	// The spawn signal follows the caller's cancellation (Go: a derived
	// context, DSH: the same AbortSignal).
	cancel()
	select {
	case <-seen.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("spawn signal does not follow the caller")
	}
}

func TestReportsAnAbortFiredDuringTheRunAsAborted(t *testing.T) {
	f := setup(t, setupOptions{})
	signal, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	f.subprocess.handler = func(subprocess.SpawnSpec) script {
		cancel(errors.New("timeout"))
		return runResult("", killed("SIGTERM"))
	}
	result := call(t, f.ctx, "glob", obj{"pattern": "*"}, callOptions{signal: signal})
	if !result.IsError || info(result).Code != SEARCH_ABORTED || !strings.Contains(text(result), "aborted before completion") {
		t.Fatal(info(result), text(result))
	}
	if !f.subprocess.handles[0].terminated() {
		t.Fatal("not terminated")
	}
}

func TestSkipsAPreAbortedRegistryCallBeforeSpawn(t *testing.T) {
	f := setup(t, setupOptions{})
	signal, cancel := context.WithCancel(context.Background())
	cancel()
	result := call(t, f.ctx, "grep", obj{"pattern": "x"}, callOptions{signal: signal})
	if !result.IsError || info(result) != (tools.ToolErrorInfo{Name: "AbortError", Code: tools.ToolAbortedBeforeDispatch}) || len(f.subprocess.spawnList()) != 0 {
		t.Fatal(info(result))
	}
}

func TestFailsAPreAbortedExecSignalBeforeSpawn(t *testing.T) {
	signal, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := RunRipgrep(&fakeSubprocess{}, fixtureWorkingDirectory{}, &tools.ToolExecution{Signal: signal, Name: "glob", CallID: "direct-pre-abort"}, "glob", []string{"--files"}, 1_000_000, 3_000, 64*1024)
	var searchErr *SearchError
	if !errors.As(err, &searchErr) || searchErr.Code != SEARCH_ABORTED || searchErr.Name != "SearchError" {
		t.Fatal(err)
	}
}

func TestTranslatesAProviderRejectionWithoutClaimingNoStart(t *testing.T) {
	f := setup(t, setupOptions{})
	signal, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	f.subprocess.handler = func(subprocess.SpawnSpec) script {
		cancel(errors.New("cancel search"))
		return script{reject: errors.New("spawn ENOENT")}
	}
	result := call(t, f.ctx, "grep", obj{"pattern": "x"}, callOptions{signal: signal})
	if !result.IsError || info(result) != (tools.ToolErrorInfo{Name: "SearchError", Code: SEARCH_FAILED}) ||
		!strings.Contains(text(result), "subprocess failed before reporting an outcome") || strings.Contains(text(result), "could not start") {
		t.Fatal(info(result), text(result))
	}
}

func TestClassifiesASynchronousSpawnCreationFailure(t *testing.T) {
	f := setup(t, setupOptions{})
	f.subprocess.handler = func(subprocess.SpawnSpec) script { return script{throw: errors.New("spawn ERR_INVALID_ARG_VALUE")} }
	result := call(t, f.ctx, "grep", obj{"pattern": "x"}, callOptions{})
	if info(result) != (tools.ToolErrorInfo{Name: "SearchError", Code: SEARCH_FAILED}) || !strings.Contains(text(result), "could not start") {
		t.Fatal(info(result), text(result))
	}
	signal, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	f.subprocess.handler = func(subprocess.SpawnSpec) script {
		cancel(errors.New("timeout"))
		return script{throw: errors.New("aborted during spawn")}
	}
	result = call(t, f.ctx, "glob", obj{"pattern": "*"}, callOptions{signal: signal})
	if info(result) != (tools.ToolErrorInfo{Name: "SearchError", Code: SEARCH_ABORTED}) || !strings.Contains(text(result), "aborted before completion") {
		t.Fatal(info(result), text(result))
	}
}

func TestResolvesTheRipgrepPathOncePerProcess(t *testing.T) {
	first, err := ResolveRgPath()
	second, _ := ResolveRgPath()
	if err != nil || first != rgPath || second != first {
		t.Fatal(first, second, err)
	}
}

func TestRejectsWhenTheImplementationDropsACollectStream(t *testing.T) {
	f := setup(t, setupOptions{})
	f.subprocess.dropReaders = true
	result := call(t, f.ctx, "glob", obj{"pattern": "*"}, callOptions{})
	if info(result) != (tools.ToolErrorInfo{Name: "SearchError", Code: SEARCH_FAILED}) || !strings.Contains(text(result), "no collected output streams") {
		t.Fatal(info(result), text(result))
	}
}

// --- exit semantics and failure classification ---

func TestExitOneIsASuccessfulEmptySearch(t *testing.T) {
	f := setup(t, setupOptions{})
	f.subprocess.handler = func(subprocess.SpawnSpec) script { return runResult("", exitCode(intp(1))) }
	if glob := call(t, f.ctx, "glob", obj{"pattern": "*.nope"}, callOptions{}); glob.IsError || text(glob) != "No files found" {
		t.Fatal(text(glob))
	}
	if grep := call(t, f.ctx, "grep", obj{"pattern": "nope"}, callOptions{}); grep.IsError || text(grep) != "No matches found" {
		t.Fatal(text(grep))
	}
}

func TestClassifiesNonzeroExits(t *testing.T) {
	f := setup(t, setupOptions{})
	cases := []struct {
		tool, code, contains string
		args                 obj
		run                  script
	}{
		{"grep", SEARCH_INVALID_PATTERN, "regex parse error", obj{"pattern": "("}, runResult("", exitCode(intp(2)), withStderr(scriptedStream{text: "rg: regex parse error:\n    (\nerror: unclosed group"}))},
		{"glob", SEARCH_INVALID_PATTERN, "pattern rejected by ripgrep", obj{"pattern": "["}, runResult("", exitCode(intp(2)), withStderr(scriptedStream{text: "rg: error parsing glob '[': unclosed character class"}))},
		{"grep", SEARCH_FAILED, "IO error", obj{"pattern": "x", "path": "missing.dir"}, runResult("", exitCode(intp(2)), withStderr(scriptedStream{text: "rg: missing.dir: IO error: no such file or directory"}))},
		{"glob", SEARCH_FAILED, "exit 3", obj{"pattern": "*"}, runResult("", exitCode(intp(3)))},
		{"grep", SEARCH_FAILED, "tail of diagnostics [stderr truncated]", obj{"pattern": "x"}, runResult("", exitCode(intp(2)), withStderr(scriptedStream{text: "tail of diagnostics", lossy: true, spillPath: "/does/not/exist-and-never-read"}))},
		{"grep", SEARCH_FAILED, "SIGKILL", obj{"pattern": "x"}, runResult("", killed("SIGKILL"))},
		{"glob", SEARCH_FAILED, "killed by signal (unknown)", obj{"pattern": "*"}, runResult("", exitCode(nil))},
	}
	for _, c := range cases {
		f.subprocess.handler = func(subprocess.SpawnSpec) script { return c.run }
		result := call(t, f.ctx, c.tool, c.args, callOptions{})
		if info(result).Code != c.code || !strings.Contains(text(result), c.contains) {
			t.Fatal(c.contains, info(result), text(result))
		}
	}
	f.subprocess.handler = func(subprocess.SpawnSpec) script { return runResult("", exitCode(intp(3))) }
	if got := text(call(t, f.ctx, "glob", obj{"pattern": "*"}, callOptions{})); got != "Error: glob search failed (exit 3)" {
		t.Fatalf("%q", got)
	}
}

// --- raw output acquisition ---

func TestRawOutputOverflow(t *testing.T) {
	f := setup(t, setupOptions{config: obj{"rawOutputMaxBytes": 16}})
	f.subprocess.handler = func(subprocess.SpawnSpec) script {
		return runResult("", withStdout(scriptedStream{text: "x", lossy: true, spillPath: "/does/not/get-read"}))
	}
	result := call(t, f.ctx, "glob", obj{"pattern": "*"}, callOptions{})
	if info(result).Code != SEARCH_RAW_OUTPUT_OVERFLOW || !strings.Contains(text(result), "narrow pattern, path, or include") {
		t.Fatal(text(result))
	}
	if got := text(result); got != "Error: glob produced more raw output than the subprocess seam retained within the 16-byte cap; narrow pattern, path, or include and retry" {
		t.Fatalf("%q", got)
	}
	f.subprocess.handler = func(subprocess.SpawnSpec) script { return runResult(strings.Repeat("x", 64) + "\n") }
	result = call(t, f.ctx, "grep", obj{"pattern": "x"}, callOptions{})
	if info(result) != (tools.ToolErrorInfo{Name: "SearchError", Code: SEARCH_RAW_OUTPUT_OVERFLOW}) ||
		text(result) != "Error: grep produced 65 bytes of raw output, over the 16-byte cap; narrow pattern, path, or include and retry" {
		t.Fatal(text(result))
	}
	d := setup(t, setupOptions{})
	d.subprocess.handler = func(subprocess.SpawnSpec) script {
		return runResult("", withStdout(scriptedStream{text: "partial", lossy: true}))
	}
	if result := call(t, d.ctx, "grep", obj{"pattern": "x"}, callOptions{}); info(result).Code != SEARCH_RAW_OUTPUT_OVERFLOW {
		t.Fatal(info(result))
	}
}

// --- cross-directory sampling ---

func expectSample(t *testing.T, got GlobSample, items []string, shown, total int) {
	t.Helper()
	if !reflect.DeepEqual(got.Items, items) || got.Shown != shown || got.Total != total {
		t.Fatalf("%+v, want %v %d %d", got, items, shown, total)
	}
}

func TestSampleAcrossTopLevel(t *testing.T) {
	paths := wAll("v/a", "v/b", "v/c", "v/d", "src/e", "guide/f")
	expectSample(t, SampleAcrossTopLevel(paths, 3, ""), wAll("v/a", "src/e", "guide/f"), 3, 3)
	expectSample(t, SampleAcrossTopLevel(paths, 5, ""), wAll("v/a", "v/b", "v/c", "src/e", "guide/f"), 3, 3)
	expectSample(t, SampleAcrossTopLevel(wAll("solo/a", "many/b", "many/c", "many/d"), 3, ""), wAll("solo/a", "many/b", "many/c"), 2, 2)
	expectSample(t, SampleAcrossTopLevel(wAll("a/1", "b/1", "c/1", "d/1"), 2, ""), wAll("a/1", "b/1"), 2, 4)
	expectSample(t, SampleAcrossTopLevel(wAll("/out/a", "/out/b", "/away/c", "/away/d"), 2, ""), wAll("/out/a", "/away/c"), 2, 2)
	expectSample(t, SampleAcrossTopLevel([]string{"a.ts", "b.ts", "c.ts"}, 2, ""), []string{"a.ts", "b.ts"}, 2, 3)
	expectSample(t, SampleAcrossTopLevel(wAll("workspace/vendor/a.ts", "workspace/vendor/b.ts", "workspace/source/c.ts", "workspace/guides/d.md"), 3, "workspace"),
		wAll("workspace/vendor/a.ts", "workspace/source/c.ts", "workspace/guides/d.md"), 3, 3)
	expectSample(t, SampleAcrossTopLevel(wAll("./vendor/a.ts", "./src/b.ts"), 2, "."), wAll("./vendor/a.ts", "./src/b.ts"), 2, 2)
	expectSample(t, SampleAcrossTopLevel(wAll("/vendor/a.ts", "/src/b.ts"), 2, w("/")), wAll("/vendor/a.ts", "/src/b.ts"), 2, 2)
	rooted := []string{strings.Join([]string{"root", "a", "one"}, sep), strings.Join([]string{"root", "a", "two"}, sep), strings.Join([]string{"root", "b", "three"}, sep)}
	expectSample(t, SampleAcrossTopLevel(rooted, 2, "root"), []string{rooted[0], rooted[2]}, 2, 2)
	expectSample(t, SampleAcrossTopLevel(wAll("other/a.ts"), 1, "src"), wAll("other/a.ts"), 1, 1)
	expectSample(t, SampleAcrossTopLevel([]string{"src"}, 1, "src"), []string{"src"}, 1, 1)
	if sep == "/" {
		// POSIX backslashes are filename characters.
		expectSample(t, SampleAcrossTopLevel([]string{`old\one`, `old\two`, "src/a"}, 2, ""), []string{`old\one`, `old\two`}, 2, 3)
	}
}

func TestSampleDoesNotRescanExhaustedEntries(t *testing.T) {
	const singletons = 12_500
	paths := make([]string, 0, 2*singletons)
	for index := range singletons {
		paths = append(paths, fmt.Sprintf("group-%d%sonly", index, sep))
	}
	for index := range singletons {
		paths = append(paths, fmt.Sprintf("late%s%d", sep, index))
	}
	start := time.Now()
	sample := SampleAcrossTopLevel(paths, len(paths)-1, "")
	if sample.Shown != singletons+1 || sample.Total != singletons+1 || len(sample.Items) != len(paths)-1 {
		t.Fatal(sample.Shown, sample.Total, len(sample.Items))
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatal(elapsed)
	}
	many := make([]string, 125_000)
	for index := range many {
		many[index] = fmt.Sprintf("dir-%d/file.txt", index)
	}
	if sample := SampleAcrossTopLevel(many, 100, ""); sample.Shown != 100 || sample.Total != 125_000 {
		t.Fatal(sample.Shown, sample.Total)
	}
}

// --- glob results ---

func TestGlobListsWorkdirRelativePaths(t *testing.T) {
	f := setup(t, setupOptions{})
	workdir := w("/sessions/s1")
	f.subprocess.handler = func(subprocess.SpawnSpec) script {
		return runResult(w("/sessions/s1/src/a.ts") + "\n" + w("/elsewhere/b.ts") + "\nrel/c.ts\n")
	}
	result := call(t, f.ctx, "glob", obj{"pattern": "*"}, callOptions{agent: agent(t, f.ctx, workdir)})
	if result.IsError {
		t.Fatal(text(result))
	}
	elsewhere := w("/elsewhere/b.ts")
	if !filepath.IsAbs(elsewhere) {
		t.Skip("POSIX absolute paths are not absolute on this platform")
	}
	expectJSON(t, result.Value, jsonOf(t, GlobValue{Root: ".", Paths: []string{filepath.Join("src", "a.ts"), elsewhere, "rel/c.ts"}}))
	if got := text(result); got != filepath.Join("src", "a.ts")+"\n"+elsewhere+"\nrel/c.ts" {
		t.Fatal(got)
	}
}

func TestGlobValidatesArguments(t *testing.T) {
	f := setup(t, setupOptions{})
	for _, c := range []struct {
		args    obj
		message string
	}{
		{obj{"pattern": "  "}, "pattern must be a non-empty string"},
		{obj{"pattern": "*", "path": " "}, "path must be a non-empty string"},
	} {
		result := call(t, f.ctx, "glob", c.args, callOptions{})
		if !strings.Contains(text(result), c.message) || info(result) != (tools.ToolErrorInfo{Name: "ToolArgsError", Code: "INVALID_ARGS"}) {
			t.Fatal(text(result))
		}
	}
}

func TestGlobThreadsAValidPathThroughToTheSpawn(t *testing.T) {
	f := setup(t, setupOptions{})
	f.subprocess.handler = func(subprocess.SpawnSpec) script { return runResult("sub/a.ts\n") }
	if result := call(t, f.ctx, "glob", obj{"pattern": "*.ts", "path": "sub"}, callOptions{}); result.IsError {
		t.Fatal(text(result))
	}
	want := append(append([]string{rgPath, "--no-config", "--files", "--glob=*.ts", "--sort=modified", "--no-ignore", "--hidden"}, vcsExcludes...), "--", "sub")
	if got := f.subprocess.spawnList()[0].Argv; !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
}

func contextOnPostExecute(t *testing.T, ctx cordis.Context, label string) {
	t.Helper()
	if _, err := tools.OnPostExecute(ctx, func(context.Context, *tools.ToolExecution, tools.ToolExecutionResult, func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		return tools.PostToolDecision{Kind: tools.DecisionAccept, AdditionalContexts: []llm.Message{llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(label)}, llm.MessageSource{Kind: "test"})}}, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func additionalText(result tools.ToolExecutionResult) string {
	if len(result.AdditionalContexts) == 0 || len(result.AdditionalContexts[0].Content) == 0 {
		return ""
	}
	return result.AdditionalContexts[0].Content[0].Text
}

func TestGlobCapsAndSavesTheFullSortedListThroughSpill(t *testing.T) {
	f := setup(t, setupOptions{config: obj{"globMaxResults": 2}, spill: true})
	contextOnPostExecute(t, f.ctx, "glob context")
	f.subprocess.handler = func(subprocess.SpawnSpec) script { return runResult("a.ts\nb.ts\nc.ts\nd.ts\n") }
	result := call(t, f.ctx, "glob", obj{"pattern": "*.ts"}, callOptions{agent: agent(t, f.ctx, "/w")})
	if result.IsError {
		t.Fatal(text(result))
	}
	expectJSON(t, result.Value, `{"root":".","paths":["a.ts","b.ts","c.ts","d.ts"]}`)
	if got := text(result); got != "a.ts\nb.ts\n\n(Showing 2 of 4 paths. Full sorted result stored at: /spill/glob-results.txt. Use the fake retrieval hint.)" {
		t.Fatalf("%q", got)
	}
	if len(f.spill.saves) != 1 {
		t.Fatal(f.spill.saves)
	}
	save := f.spill.saves[0]
	if save.Owner.SessionID != "session-1" || save.Source.ToolName != "glob" || save.Source.Label != "result" || save.Source.Kind != "tool" ||
		save.Source.CallID == "" || save.SuggestedName != "glob-results.txt" || save.Content != "a.ts\nb.ts\nc.ts\nd.ts" {
		t.Fatalf("%+v", save)
	}
	if additionalText(result) != "glob context" {
		t.Fatal(result.AdditionalContexts)
	}
}

func TestGlobOverCapPages(t *testing.T) {
	cases := []struct {
		config obj
		stdout string
		args   obj
		want   string
		has    []string
	}{
		{obj{"globMaxResults": 3}, strings.Join(wAll("vendor/a.ts", "vendor/b.ts", "vendor/c.ts", "src/d.ts", "guide/e.md", "top.txt"), "\n"), obj{"pattern": "*"},
			strings.Join(wAll("vendor/a.ts", "src/d.ts", "guide/e.md"), "\n") + "\n\n" +
				"(Showing 3 of 6 paths, sampled across 3 of the 4 top-level entries this pattern matched " +
				"instead of taken in modification-time order. Narrow path to inspect a specific subtree. " +
				"The complete result could not be saved; narrow pattern or path to see more.)", nil},
		{obj{"globMaxResults": 3, "sampleOverCapGlobResults": false}, "vendor/a.ts\nvendor/b.ts\nvendor/c.ts\nsrc/d.ts\nguide/e.md", obj{"pattern": "*"},
			"vendor/a.ts\nvendor/b.ts\nvendor/c.ts\n\n(Showing 3 of 5 paths. The complete result could not be saved; narrow pattern or path to see more.)", nil},
		{obj{"globMaxResults": 3}, strings.Join(wAll("workspace/vendor/a.ts", "workspace/vendor/b.ts", "workspace/source/c.ts", "workspace/guides/d.md"), "\n"), obj{"pattern": "*", "path": w("workspace")},
			"", []string{strings.Join(wAll("workspace/vendor/a.ts", "workspace/source/c.ts", "workspace/guides/d.md"), "\n"), "sampled across 3 of the 3 top-level entries"}},
		{obj{"globMaxResults": 3}, strings.Join(wAll("vendor/a.ts", "vendor/b.ts", "vendor/c.ts", "src/d.ts"), "\n"), obj{"pattern": "*"},
			strings.Join(wAll("vendor/a.ts", "vendor/b.ts", "src/d.ts"), "\n") + "\n\n" +
				"(Showing 3 of 4 paths, sampled across 2 of the 2 top-level entries this pattern matched " +
				"instead of taken in modification-time order. " +
				"The complete result could not be saved; narrow pattern or path to see more.)", nil},
		{obj{"globMaxResults": 4}, "vendor/a.ts\nvendor/b.ts\nsrc/c.ts\n", obj{"pattern": "*"}, "vendor/a.ts\nvendor/b.ts\nsrc/c.ts", nil},
		{obj{"globMaxResults": 2}, "a.ts\nb.ts\nc.ts\n", obj{"pattern": "*"},
			"a.ts\nb.ts\n\n(Showing 2 of 3 paths. The complete result could not be saved; narrow pattern or path to see more.)", nil},
	}
	for _, c := range cases {
		f := setup(t, setupOptions{config: c.config})
		f.subprocess.handler = func(subprocess.SpawnSpec) script { return runResult(c.stdout) }
		got := text(call(t, f.ctx, "glob", c.args, callOptions{agent: agent(t, f.ctx, "/w")}))
		if c.want != "" && got != c.want {
			t.Fatalf("got  %q\nwant %q", got, c.want)
		}
		for _, part := range c.has {
			if !strings.Contains(got, part) {
				t.Fatalf("%q lacks %q", got, part)
			}
		}
	}
}

func TestGlobSamplesRelativeToAnAbsoluteSearchRoot(t *testing.T) {
	workdir, err := filepath.Abs(w("/w"))
	if err != nil {
		t.Fatal(err)
	}
	f := setup(t, setupOptions{config: obj{"globMaxResults": 3}})
	f.subprocess.handler = func(subprocess.SpawnSpec) script {
		var lines []string
		for _, rel := range []string{"workspace/vendor/a.ts", "workspace/vendor/b.ts", "workspace/source/c.ts", "workspace/guides/d.md"} {
			lines = append(lines, filepath.Join(workdir, w(rel)))
		}
		return runResult(strings.Join(lines, "\n"))
	}
	got := text(call(t, f.ctx, "glob", obj{"pattern": "*", "path": filepath.Join(workdir, "workspace")}, callOptions{agent: agent(t, f.ctx, workdir)}))
	if !strings.Contains(got, strings.Join(wAll("workspace/vendor/a.ts", "workspace/source/c.ts", "workspace/guides/d.md"), "\n")) || !strings.Contains(got, "sampled across 3 of the 3 top-level entries") {
		t.Fatal(got)
	}
}

func TestGlobDoesNotSpillWhenTheResultFits(t *testing.T) {
	f := setup(t, setupOptions{spill: true})
	f.subprocess.handler = func(subprocess.SpawnSpec) script { return runResult("a.ts\nb.ts\n") }
	if got := text(call(t, f.ctx, "glob", obj{"pattern": "*"}, callOptions{agent: agent(t, f.ctx, "/w")})); got != "a.ts\nb.ts" || len(f.spill.saves) != 0 {
		t.Fatal(got, f.spill.saves)
	}
}

func TestGlobPreservesADownstreamValueReplacement(t *testing.T) {
	f := setup(t, setupOptions{config: obj{"globMaxResults": 1}, spill: true})
	if _, err := tools.OnPostExecute(f.ctx, func(context.Context, *tools.ToolExecution, tools.ToolExecutionResult, func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		return tools.PostToolDecision{Kind: tools.DecisionAccept, HasValue: true, Value: GlobValue{Root: ".", Paths: []string{"replacement-a.ts", "replacement-b.ts"}}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	f.subprocess.handler = func(subprocess.SpawnSpec) script { return runResult("old-a.ts\nold-b.ts\n") }
	result := call(t, f.ctx, "glob", obj{"pattern": "*.ts"}, callOptions{agent: agent(t, f.ctx, "/w")})
	if result.IsError {
		t.Fatal(text(result))
	}
	expectJSON(t, result.Value, `{"root":".","paths":["replacement-a.ts","replacement-b.ts"]}`)
	if !strings.Contains(text(result), "replacement-a.ts") || strings.Contains(text(result), "old-a.ts") || len(f.spill.saves) != 0 {
		t.Fatal(text(result))
	}
}

func TestGlobKeepsTheFullNestedValueWithoutATopLevelSpill(t *testing.T) {
	f := setup(t, setupOptions{config: obj{"globMaxResults": 2}, spill: true})
	parent := parentToken(t, f.ctx)
	f.subprocess.handler = func(subprocess.SpawnSpec) script { return runResult("a.ts\nb.ts\nc.ts\nd.ts\n") }
	result := call(t, f.ctx, "glob", obj{"pattern": "*.ts"}, callOptions{agent: agent(t, f.ctx, "/w"), parent: parent})
	if result.IsError {
		t.Fatal(text(result))
	}
	expectJSON(t, result.Value, `{"root":".","paths":["a.ts","b.ts","c.ts","d.ts"]}`)
	if got := text(result); got != "a.ts\nb.ts\n\n(Showing 2 of 4 paths. The complete result could not be saved; narrow pattern or path to see more.)" || len(f.spill.saves) != 0 {
		t.Fatal(got)
	}
}

func TestGlobKeepsTheInlinePageWhenTheSpillIsUnavailable(t *testing.T) {
	for _, mode := range []struct {
		label                  string
		fail, spill, ownerless bool
	}{
		{"no spill backend loaded", false, false, false},
		{"saveText fails", true, true, false},
		{"no session owner", false, true, true},
	} {
		f := setup(t, setupOptions{config: obj{"globMaxResults": 1}, spill: mode.spill})
		if mode.fail {
			f.spill.failWith = errors.New("disk full")
		}
		f.subprocess.handler = func(subprocess.SpawnSpec) script { return runResult("a.ts\nb.ts\n") }
		options := callOptions{}
		if !mode.ownerless {
			options.agent = agent(t, f.ctx, "/w")
		}
		result := call(t, f.ctx, "glob", obj{"pattern": "*"}, options)
		if result.IsError || text(result) != "a.ts\n\n(Showing 1 of 2 paths. The complete result could not be saved; narrow pattern or path to see more.)" {
			t.Fatal(mode.label, text(result))
		}
	}
}

// --- grep results ---

func TestGrepGroupsMatchesByFileWithLineNumbers(t *testing.T) {
	f := setup(t, setupOptions{})
	f.subprocess.handler = func(subprocess.SpawnSpec) script {
		return runResult(strings.Join([]string{
			`{"type":"begin","data":{"path":{"text":"a.ts"}}}`,
			matchLine("a.ts", 3, "const x = 1\n"),
			matchLine("a.ts", 9, "const y = 2\n"),
			`{"type":"end","data":{"path":{"text":"a.ts"}}}`,
			matchLine("b.ts", 1, "const z = 3"),
			`{"type":"summary","data":{}}`,
			"",
		}, "\n"))
	}
	result := call(t, f.ctx, "grep", obj{"pattern": "const"}, callOptions{})
	if result.IsError {
		t.Fatal(text(result))
	}
	expectJSON(t, result.Value, `{"matches":[{"path":"a.ts","lineNumber":3,"line":"const x = 1"},{"path":"a.ts","lineNumber":9,"line":"const y = 2"},{"path":"b.ts","lineNumber":1,"line":"const z = 3"}]}`)
	if got := text(result); got != "Found 3 matches\n\na.ts\nLine 3: const x = 1\nLine 9: const y = 2\n\nb.ts\nLine 1: const z = 3" {
		t.Fatalf("%q", got)
	}
}

func TestGrepRenderingDetails(t *testing.T) {
	f := setup(t, setupOptions{config: obj{"grepMaxLineBytes": 7}})
	f.subprocess.handler = func(subprocess.SpawnSpec) script { return runResult(matchLine("a.ts", 1, "hit") + "\n") }
	if got := text(call(t, f.ctx, "grep", obj{"pattern": "hit"}, callOptions{})); got != "Found 1 match\n\na.ts\nLine 1: hit" {
		t.Fatal(got)
	}
	workdir, _ := filepath.Abs(w("/sessions/s1"))
	f.subprocess.handler = func(subprocess.SpawnSpec) script {
		return runResult(matchLine(filepath.Join(workdir, "deep", "a.ts"), 2, "hit") + "\n")
	}
	if got := text(call(t, f.ctx, "grep", obj{"pattern": "hit", "path": workdir}, callOptions{agent: agent(t, f.ctx, workdir)})); !strings.Contains(got, filepath.Join("deep", "a.ts")+"\nLine 2: hit") {
		t.Fatal(got)
	}
	f.subprocess.handler = func(subprocess.SpawnSpec) script { return runResult(matchLine("a.txt", 1, "aéaéaéaé") + "\n") }
	result := call(t, f.ctx, "grep", obj{"pattern": "a"}, callOptions{})
	expectJSON(t, result.Value, `{"matches":[{"path":"a.txt","lineNumber":1,"line":"aéaéaéaé"}]}`)
	if !strings.Contains(text(result), "Line 1: aéaéa (line truncated)") {
		t.Fatal(text(result))
	}
	d := setup(t, setupOptions{})
	d.subprocess.handler = func(subprocess.SpawnSpec) script {
		return runResult(`{"type":"match","data":{"path":{"text":"bin.dat"},"lines":{"bytes":"AAECww=="},"line_number":4}}` + "\n")
	}
	if got := text(call(t, d.ctx, "grep", obj{"pattern": "x"}, callOptions{})); !strings.Contains(got, "Line 4: (line is not valid UTF-8)") {
		t.Fatal(got)
	}
	matches, err := ParseGrepMatches(matchLine("a.txt", 1, "windows line\r\n") + "\n")
	if err != nil || matches[0].Line != "windows line" {
		t.Fatal(matches, err)
	}
}

func TestGrepCapsAndSpillsTheFullFormattedMatchList(t *testing.T) {
	f := setup(t, setupOptions{config: obj{"grepMaxMatches": 2}, spill: true})
	contextOnPostExecute(t, f.ctx, "grep context")
	f.subprocess.handler = func(subprocess.SpawnSpec) script {
		return runResult(strings.Join([]string{matchLine("a.ts", 1, "one"), matchLine("a.ts", 2, "two"), matchLine("b.ts", 3, "three"), ""}, "\n"))
	}
	result := call(t, f.ctx, "grep", obj{"pattern": "e"}, callOptions{agent: agent(t, f.ctx, "/w")})
	expectJSON(t, result.Value, `{"matches":[{"path":"a.ts","lineNumber":1,"line":"one"},{"path":"a.ts","lineNumber":2,"line":"two"},{"path":"b.ts","lineNumber":3,"line":"three"}]}`)
	if got := text(result); got != "Found 2 of 3 matches\n\na.ts\nLine 1: one\nLine 2: two\n\n(Full grep result stored at: /spill/grep-results.txt. Use the fake retrieval hint.)" {
		t.Fatalf("%q", got)
	}
	save := f.spill.saves[0]
	if save.Source.ToolName != "grep" || save.Source.Label != "result" || save.SuggestedName != "grep-results.txt" ||
		save.Content != "Found 3 matches\n\na.ts\nLine 1: one\nLine 2: two\n\nb.ts\nLine 3: three" {
		t.Fatalf("%+v", save)
	}
	if additionalText(result) != "grep context" {
		t.Fatal(result.AdditionalContexts)
	}
}

func TestGrepPreservesADownstreamValueReplacement(t *testing.T) {
	f := setup(t, setupOptions{config: obj{"grepMaxMatches": 1}, spill: true})
	if _, err := tools.OnPostExecute(f.ctx, func(context.Context, *tools.ToolExecution, tools.ToolExecutionResult, func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		return tools.PostToolDecision{Kind: tools.DecisionAccept, HasValue: true, Value: GrepValue{Matches: []GrepMatch{{"replacement.ts", 7, "first"}, {"replacement.ts", 8, "second"}}}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	f.subprocess.handler = func(subprocess.SpawnSpec) script { return runResult(matchLine("old.ts", 1, "old") + "\n") }
	result := call(t, f.ctx, "grep", obj{"pattern": "old"}, callOptions{agent: agent(t, f.ctx, "/w")})
	expectJSON(t, result.Value, `{"matches":[{"path":"replacement.ts","lineNumber":7,"line":"first"},{"path":"replacement.ts","lineNumber":8,"line":"second"}]}`)
	if !strings.Contains(text(result), "replacement.ts") || strings.Contains(text(result), "old.ts") || len(f.spill.saves) != 0 {
		t.Fatal(text(result))
	}
}

func TestGrepNestedAndUnsavedRemainders(t *testing.T) {
	f := setup(t, setupOptions{config: obj{"grepMaxMatches": 1}, spill: true})
	parent := parentToken(t, f.ctx)
	f.subprocess.handler = func(subprocess.SpawnSpec) script {
		return runResult(matchLine("a.ts", 1, "one") + "\n" + matchLine("b.ts", 2, "two") + "\n")
	}
	result := call(t, f.ctx, "grep", obj{"pattern": "o"}, callOptions{agent: agent(t, f.ctx, "/w"), parent: parent})
	expectJSON(t, result.Value, `{"matches":[{"path":"a.ts","lineNumber":1,"line":"one"},{"path":"b.ts","lineNumber":2,"line":"two"}]}`)
	if got := text(result); got != "Found 1 of 2 matches\n\na.ts\nLine 1: one\n\n(The complete result could not be saved; narrow pattern, path, or include to see more.)" || len(f.spill.saves) != 0 {
		t.Fatal(got)
	}
	d := setup(t, setupOptions{config: obj{"grepMaxMatches": 1}})
	d.subprocess.handler = func(subprocess.SpawnSpec) script {
		return runResult(matchLine("a.ts", 1, "one") + "\n" + matchLine("a.ts", 2, "two") + "\n")
	}
	result = call(t, d.ctx, "grep", obj{"pattern": "o"}, callOptions{agent: agent(t, d.ctx, "/w")})
	if result.IsError || text(result) != "Found 1 of 2 matches\n\na.ts\nLine 1: one\n\n(The complete result could not be saved; narrow pattern, path, or include to see more.)" {
		t.Fatal(text(result))
	}
}

func TestGrepTreatsAnEmptyIncludeAsOmitted(t *testing.T) {
	f := setup(t, setupOptions{})
	f.subprocess.handler = func(subprocess.SpawnSpec) script { return runResult(matchLine("notes.md", 1, "alpha")) }
	omitted := call(t, f.ctx, "grep", obj{"pattern": "alpha", "path": "."}, callOptions{})
	empty := call(t, f.ctx, "grep", obj{"pattern": "alpha", "path": ".", "include": ""}, callOptions{})
	if empty.IsError || text(empty) != "Found 1 match\n\nnotes.md\nLine 1: alpha" || text(empty) != text(omitted) {
		t.Fatal(text(empty))
	}
	want := []string{rgPath, "--no-config", "--json", "--regexp=alpha", "--", "."}
	for _, spec := range f.subprocess.spawnList() {
		if !reflect.DeepEqual(spec.Argv, want) {
			t.Fatal(spec.Argv)
		}
	}
}

func TestGrepRejectsMalformedArgumentsBeforeSpawning(t *testing.T) {
	f := setup(t, setupOptions{})
	for _, c := range []struct {
		args    obj
		message string
	}{
		{obj{"include": ""}, "pattern"},
		{obj{"pattern": "", "include": ""}, "pattern must be a non-empty string"},
		{obj{"pattern": 1, "include": ""}, "pattern"},
		{obj{"pattern": "x", "path": "", "include": ""}, "path must be a non-empty string"},
		{obj{"pattern": "x", "path": "  ", "include": ""}, "path must be a non-empty string"},
		{obj{"pattern": "x", "path": 1, "include": ""}, "path"},
		{obj{"pattern": "x", "include": nil}, "include"},
		{obj{"pattern": "x", "include": false}, "include"},
		{obj{"pattern": "x", "include": 1}, "include"},
		{obj{"pattern": "x", "include": []any{}}, "include"},
		{obj{"pattern": ""}, "pattern must be a non-empty string"},
		{obj{"pattern": "x", "path": "  "}, "path must be a non-empty string"},
		{obj{"pattern": "x", "include": "  "}, "include must be a non-empty glob"},
		{obj{"pattern": "x", "include": "!*.ts"}, "negated patterns"},
		{obj{"pattern": "x", "include": "*.ts,*.js"}, "comma-separated list"},
	} {
		result := call(t, f.ctx, "grep", c.args, callOptions{})
		if !result.IsError || !strings.Contains(text(result), c.message) || info(result) != (tools.ToolErrorInfo{Name: "ToolArgsError", Code: "INVALID_ARGS"}) {
			t.Fatal(c.args, text(result))
		}
	}
	if len(f.subprocess.spawnList()) != 0 {
		t.Fatal("spawned")
	}
	f.subprocess.handler = func(subprocess.SpawnSpec) script { return runResult("", exitCode(intp(1))) }
	if result := call(t, f.ctx, "grep", obj{"pattern": "  ", "include": "*.{ts,tsx}"}, callOptions{}); result.IsError {
		t.Fatal(text(result))
	}
}

func TestGrepTransportFailures(t *testing.T) {
	f := setup(t, setupOptions{})
	for _, line := range []string{
		"not json at all",
		"42",
		`{"type":"match"}`,
		`{"type":"match","data":{"path":{},"lines":{"text":"x"},"line_number":1}}`,
		`{"type":"match","data":{"path":"a.ts","lines":{"text":"x"},"line_number":1}}`,
		`{"type":"match","data":{"path":{"text":"a.ts"},"lines":{"text":"x"}}}`,
		`{"type":"match","data":{"path":{"text":"a.ts"},"line_number":1}}`,
		`{"type":"match","data":{"path":{"text":"a.ts"},"lines":{},"line_number":1}}`,
	} {
		f.subprocess.handler = func(subprocess.SpawnSpec) script { return runResult(line + "\n") }
		result := call(t, f.ctx, "grep", obj{"pattern": "x"}, callOptions{})
		if !result.IsError || info(result) != (tools.ToolErrorInfo{Name: "SearchError", Code: SEARCH_FAILED}) {
			t.Fatal(line, text(result))
		}
	}
}

func TestSettlesEverySpawnedSearchHandle(t *testing.T) {
	f := setup(t, setupOptions{})
	f.subprocess.handler = func(subprocess.SpawnSpec) script { return runResult("a.ts\n") }
	call(t, f.ctx, "glob", obj{"pattern": "*"}, callOptions{})
	f.subprocess.handler = func(subprocess.SpawnSpec) script {
		return runResult("", exitCode(intp(2)), withStderr(scriptedStream{text: "boom"}))
	}
	call(t, f.ctx, "grep", obj{"pattern": "x"}, callOptions{})
	if len(f.subprocess.spawnList()) != 2 {
		t.Fatal(len(f.subprocess.spawnList()))
	}
	for _, handle := range f.subprocess.handles {
		if !handle.settled.Load() {
			t.Fatal("unsettled handle")
		}
	}
}

// --- presentation ---

func TestPresentCallTitles(t *testing.T) {
	for _, c := range []struct {
		view tools.ToolCallView
		want string
	}{
		{PresentGlobCall(GlobArgs{Pattern: "**/*.ts"}), `{"card":"generic","title":"Glob **/*.ts","kind":"search","rawInput":"**/*.ts"}`},
		{PresentGlobCall(GlobArgs{Pattern: "*.md", Path: strp("docs")}), `{"card":"generic","title":"Glob *.md in docs","kind":"search","rawInput":"*.md"}`},
		{PresentGrepCall(GrepArgs{Pattern: "todo"}), `{"card":"generic","title":"Grep todo","kind":"search","rawInput":"todo"}`},
		{PresentGrepCall(GrepArgs{Pattern: "todo", Include: strp("")}), `{"card":"generic","title":"Grep todo","kind":"search","rawInput":"todo"}`},
		{PresentGrepCall(GrepArgs{Pattern: "todo", Path: strp("src"), Include: strp("")}), `{"card":"generic","title":"Grep todo in src","kind":"search","rawInput":"todo"}`},
		{PresentGrepCall(GrepArgs{Pattern: "todo", Path: strp("src"), Include: strp("*.ts")}), `{"card":"generic","title":"Grep todo in src (*.ts)","kind":"search","rawInput":"todo"}`},
	} {
		if got := jsonOf(t, c.view); got != c.want {
			t.Fatalf("got  %s\nwant %s", got, c.want)
		}
	}
}

func toolResult(result tools.ToolExecutionResult) tools.ToolResult {
	return tools.ToolResult{Content: result.Content, IsError: result.IsError, Meta: result.Meta}
}

func TestGrepProjectsASearchCardFromARealExecute(t *testing.T) {
	f := setup(t, setupOptions{config: obj{"grepMaxMatches": 2}})
	f.subprocess.handler = func(subprocess.SpawnSpec) script {
		return runResult(strings.Join([]string{matchLine("a.ts", 1, "one"), matchLine("a.ts", 2, "two"), matchLine("b.ts", 3, "three"), ""}, "\n"))
	}
	result := call(t, f.ctx, "grep", obj{"pattern": "e"}, callOptions{agent: agent(t, f.ctx, "/w")})
	meta := `{"shape":"matches","files":[{"path":"a.ts","matches":[{"lineNumber":1,"line":"one"},{"lineNumber":2,"line":"two"}]}],"truncated":true,"total":3}`
	expectJSON(t, result.Meta, meta)
	if got := jsonOf(t, PresentGrepResult(GrepArgs{Pattern: "e"}, toolResult(result))); got != `{"card":"search","shape":"matches","files":[{"path":"a.ts","matches":[{"lineNumber":1,"line":"one"},{"lineNumber":2,"line":"two"}]}],"truncated":true,"total":3}` {
		t.Fatal(got)
	}
	// The registered definition's presenter reads the same projection.
	view := getTool(t, f, "grep").PresentResult(json.RawMessage(`{"pattern":"e"}`), toolResult(result))
	if view == nil || view.ResultCard() != "search" {
		t.Fatal(view)
	}
}

func TestGlobProjectsASearchCardFromARealExecute(t *testing.T) {
	f := setup(t, setupOptions{config: obj{"globMaxResults": 2}})
	f.subprocess.handler = func(subprocess.SpawnSpec) script { return runResult("a.ts\nb.ts\nc.ts\n") }
	result := call(t, f.ctx, "glob", obj{"pattern": "*.ts"}, callOptions{agent: agent(t, f.ctx, "/w")})
	expectJSON(t, result.Meta, `{"shape":"paths","paths":["a.ts","b.ts"],"truncated":true,"total":3}`)
	if got := jsonOf(t, PresentGlobResult(GlobArgs{Pattern: "*.ts"}, toolResult(result))); got != `{"card":"search","shape":"paths","paths":["a.ts","b.ts"],"truncated":true,"total":3}` {
		t.Fatal(got)
	}
}

func TestNestedDispatchProjectsSearchMetadata(t *testing.T) {
	f := setup(t, setupOptions{})
	parent := parentToken(t, f.ctx)
	f.subprocess.handler = func(subprocess.SpawnSpec) script { return runResult(matchLine("a.ts", 1, "one") + "\n") }
	result := call(t, f.ctx, "grep", obj{"pattern": "o"}, callOptions{agent: agent(t, f.ctx, "/w"), parent: parent})
	expectJSON(t, result.Meta, `{"shape":"matches","files":[{"path":"a.ts","matches":[{"lineNumber":1,"line":"one"}]}],"truncated":false,"total":1}`)
	if got := jsonOf(t, PresentGrepResult(GrepArgs{Pattern: "o"}, toolResult(result))); got != `{"card":"search","shape":"matches","files":[{"path":"a.ts","matches":[{"lineNumber":1,"line":"one"}]}],"truncated":false,"total":1}` {
		t.Fatal(got)
	}
}

func TestPresentResultFallsBack(t *testing.T) {
	errorResult := tools.ToolResult{Content: []llm.ContentBlock{llm.TextBlock("boom")}, IsError: true}
	if PresentGrepResult(GrepArgs{}, errorResult) != nil || PresentGlobResult(GlobArgs{}, errorResult) != nil {
		t.Fatal("error result presented")
	}
	paths := tools.ToolResult{Meta: json.RawMessage(`{"shape":"paths","paths":["a.ts"],"truncated":false,"total":1}`)}
	matches := tools.ToolResult{Meta: json.RawMessage(`{"shape":"matches","files":[],"truncated":false,"total":0}`)}
	if PresentGrepResult(GrepArgs{}, paths) != nil || PresentGlobResult(GlobArgs{}, matches) != nil {
		t.Fatal("other tool's shape presented")
	}
	malformed := tools.ToolResult{Meta: json.RawMessage(`{"shape":"matches","files":"nope","truncated":false,"total":0}`)}
	if PresentGrepResult(GrepArgs{}, malformed) != nil || PresentGlobResult(GlobArgs{}, tools.ToolResult{Meta: json.RawMessage(`42`)}) != nil {
		t.Fatal("malformed meta presented")
	}
}

// --- helpers ---

func TestHelpers(t *testing.T) {
	root, _ := filepath.Abs(w("/w"))
	for _, c := range []struct{ path, want string }{
		{filepath.Join(root, "a", "b.ts"), filepath.Join("a", "b.ts")},
		{root, "."},
		{filepath.Join(filepath.Dir(root), "other", "b.ts"), filepath.Join(filepath.Dir(root), "other", "b.ts")},
		{root + "-sibling" + sep + "b.ts", root + "-sibling" + sep + "b.ts"},
		{"rel/b.ts", "rel/b.ts"},
		{root + sep + ".." + sep + "up.ts", root + sep + ".." + sep + "up.ts"},
	} {
		if got := ToWorkdirRelative(c.path, root); got != c.want {
			t.Fatalf("%s: %s", c.path, got)
		}
	}
	if PreviewLine("short", 100) != "short" {
		t.Fatal("preview")
	}
	if got := FormatGrepMatches([]GrepMatch{{"b.ts", 2, "x"}, {"a.ts", 1, "y"}, {"b.ts", 5, "z"}}); got != "b.ts\nLine 2: x\nLine 5: z\n\na.ts\nLine 1: y" {
		t.Fatal(got)
	}
}

// --- search guidance registered with its tools ---

var originalSearchGuidance = map[string]string{
	"glob": "Use the glob tool — not shell find — to discover files by path pattern.",
	"grep": "Use the grep tool — not shell grep or rg — to search file contents. Use read on a matched file when you need surrounding context.",
}

func withPersona(sections ...string) string {
	return strings.Join(append([]string{"You are an AI agent powered by DeepSeek Harness."}, sections...), "\n\n")
}

type scopeKey struct{ _ byte }

func TestRendersTheGuidanceOfTheToolsAScopeAllows(t *testing.T) {
	for _, allow := range [][]string{{}, {"glob"}, {"grep"}, {"glob", "grep"}} {
		f := setup(t, setupOptions{})
		key := &scopeKey{}
		scoped, err := scope.CreateScope(f.ctx, key, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.Restrict(scoped.Ctx, tools.ToolRestriction{Allow: allow}); err != nil {
			t.Fatal(err)
		}
		assembly, err := f.prompt.Assemble(context.Background(), &systemprompt.AssembleContext{Scope: key})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, tool := range assembly.Tools {
			got = append(got, tool.Name)
		}
		if !reflect.DeepEqual(append([]string{}, got...), append([]string{}, allow...)) && !(len(got) == 0 && len(allow) == 0) {
			t.Fatal(allow, got)
		}
		var sections []string
		for _, name := range allow {
			sections = append(sections, originalSearchGuidance[name])
		}
		if rendered := renderPrompt(t, f.prompt, key); rendered != withPersona(sections...) {
			t.Fatalf("%v\n%q", allow, rendered)
		}
		_ = scoped.Dispose()
	}
}

func TestMentionsReadInTheGrepParagraphRegardless(t *testing.T) {
	f := setup(t, setupOptions{})
	if definition, _ := f.svc.Get("read", nil); definition != nil {
		t.Fatal("read registered")
	}
	if got := renderPrompt(t, f.prompt, nil); got != withPersona(originalSearchGuidance["glob"], originalSearchGuidance["grep"]) {
		t.Fatalf("%q", got)
	}
}

// --- rg-path.spec.ts ---

func TestResolutionFailureIsAPerCallSearchFailed(t *testing.T) {
	// A missing ripgrep fails the spawn (not the package load) and surfaces
	// as SEARCH_FAILED; the spawner is a seam, so script the resolution
	// failure there.
	failing := &fakeSubprocess{handler: func(subprocess.SpawnSpec) script {
		return script{throw: errors.New("ripgrep: no packaged rg sidecar beside the executable and no rg on PATH")}
	}}
	_, err := RunRipgrep(failing, fixtureWorkingDirectory{}, &tools.ToolExecution{Signal: context.Background(), Name: "glob", CallID: "missing-platform-package"}, "glob", []string{"--files"}, 1_000_000, 3_000, 64*1024)
	var searchErr *SearchError
	if !errors.As(err, &searchErr) || searchErr.Code != SEARCH_FAILED || searchErr.Name != "SearchError" {
		t.Fatal(err)
	}
}
