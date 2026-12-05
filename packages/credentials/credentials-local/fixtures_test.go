// Shared test fixtures for the ports of DSH
// packages/credentials/credentials-local/tests/*.spec.ts.

package credentialslocal

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
)

func boolp(v bool) *bool         { return &v }
func floatp(v float64) *float64  { return &v }
func noWatch(path string) Config { return Config{Path: path, Watch: boolp(false)} }
func mustRef(name string) credentials.CredentialRef {
	ref, err := credentials.NewCredentialRef(name)
	if err != nil {
		panic(err)
	}
	return ref
}

// writeCredentials seeds a document owner-only, as the provider creates it.
//
// The edit lands atomically (write a sibling temp file, then rename over the
// document), which is what the external editors and backup restores this
// provider watches do, and what its own writer does (`writeFileAtomic`). A
// plain os.WriteFile truncates first: a refresh that was queued earlier (a
// watcher event, the ready reconcile) and finally runs on its own goroutine
// during that window reads an empty document, which legitimately publishes a
// removal of every reference, and the next refresh publishes them back — two
// `credentials/reference-updated` events for one edit. That window is a
// fixture artifact, not provider behavior, so the fixture must not have it.
func writeCredentials(t *testing.T, file, text string) {
	t.Helper()
	temp, err := os.CreateTemp(filepath.Dir(file), ".credentials-*.tmp")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := temp.WriteString(text); err != nil {
		_ = temp.Close()
		t.Fatal(err)
	}
	if err := temp.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(temp.Name(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(temp.Name(), file); err != nil {
		t.Fatal(err)
	}
}

func readText(t *testing.T, file string) string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func tempPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), ".credentials.yaml")
}

// logSink captures every log record.
type logSink struct {
	mu      sync.Mutex
	records []cordis.LogRecord
}

func (s *logSink) Export(record cordis.LogRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records = append(s.records, record)
}

func (s *logSink) warnings(containing string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, r := range s.records {
		if r.Level == cordis.LogWarn && strings.Contains(r.Message, containing) {
			out = append(out, r.Message)
		}
	}
	return out
}

func (s *logSink) all() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b strings.Builder
	for _, r := range s.records {
		b.WriteString(r.Message + "\n")
	}
	return b.String()
}

// booted is one composition: the root context, the plugin fiber, and the
// mounted provider.
type booted struct {
	root     cordis.Context
	fiber    *cordis.Fiber
	service  credentials.CredentialProvider
	local    *LocalCredentialProvider
	logs     *logSink
	disposed bool
}

func (b *booted) dispose(t *testing.T) {
	t.Helper()
	if b.disposed {
		return
	}
	b.disposed = true
	if err := b.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
}

// configValue renders a Config as the Loader's mapping shape: the plugin
// declares DSH's `Config` schema, and the Loader validates a mapping, exactly
// as a `cordis.patch.yml` row supplies one.
func configValue(config Config) any {
	out := map[string]any{}
	if config.Path != "" {
		out["path"] = config.Path
	}
	if config.DshHome != "" {
		out["dshHome"] = config.DshHome
	}
	if config.Watch != nil {
		out["watch"] = *config.Watch
	}
	if config.DebounceMs != nil {
		out["debounceMs"] = *config.DebounceMs
	}
	return out
}

// tryBoot activates the plugin on a fresh root; layers, when non-nil, are
// provided as the launch environment first.
func tryBoot(t *testing.T, config Config, layers []launchenvironment.LaunchEnvironmentLayerInput) (*booted, error) {
	t.Helper()
	root := cordis.Root()
	logs := &logSink{}
	if _, err := root.LogExporter(logs); err != nil {
		t.Fatal(err)
	}
	if layers != nil {
		if _, err := root.Provide(launchenvironment.LaunchEnvironmentKey, launchenvironment.CreateLaunchEnvironmentSnapshot(layers)); err != nil {
			t.Fatal(err)
		}
	}
	fiber, err := root.Plugin(Plugin{}, configValue(config))
	if err != nil {
		return nil, err
	}
	if fiber.Error() != nil {
		return nil, fiber.Error()
	}
	b := &booted{root: root, fiber: fiber, logs: logs}
	service, ok := root.Get(credentials.Key)
	if !ok {
		t.Fatal("credentials service not mounted")
	}
	b.service = service
	b.local = service.(*LocalCredentialProvider)
	t.Cleanup(func() { b.dispose(t) })
	return b, nil
}

func boot(t *testing.T, config Config) *booted {
	t.Helper()
	b, err := tryBoot(t, config, nil)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func bootLayered(t *testing.T, path string, layers []launchenvironment.LaunchEnvironmentLayerInput) *booted {
	t.Helper()
	b, err := tryBoot(t, noWatch(path), layers)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func expectBootError(t *testing.T, config Config, pattern string) error {
	t.Helper()
	_, err := tryBoot(t, config, nil)
	if err == nil {
		t.Fatalf("boot should fail matching %s", pattern)
	}
	if !regexp.MustCompile(pattern).MatchString(err.Error()) {
		t.Fatalf("boot error %q does not match %s", err, pattern)
	}
	return err
}

// events records the subjects of one event name.
type events struct {
	mu   sync.Mutex
	seen []string
}

func (e *events) list() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.seen...)
}

func listen(t *testing.T, ctx cordis.Context, name string) *events {
	t.Helper()
	e := &events{}
	if _, err := ctx.On(name, func(args []cordis.Value) cordis.EventResult {
		e.mu.Lock()
		defer e.mu.Unlock()
		switch v := args[0].(type) {
		case credentials.CredentialRef:
			e.seen = append(e.seen, string(v))
		case credentials.CredentialKey:
			e.seen = append(e.seen, string(v))
		}
		return cordis.Continue()
	}); err != nil {
		t.Fatal(err)
	}
	return e
}

func updates(t *testing.T, b *booted) *events {
	return listen(t, b.root, credentials.EventReferenceUpdated)
}

func recordUpdates(t *testing.T, b *booted) *events {
	return listen(t, b.root, credentials.EventRecordUpdated)
}

func resolved(t *testing.T, p credentials.CredentialProvider, ref credentials.CredentialRef) *credentials.ResolvedCredential {
	t.Helper()
	r, err := p.Resolve(ref)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func expectResolved(t *testing.T, p credentials.CredentialProvider, ref credentials.CredentialRef, value, source string) {
	t.Helper()
	r := resolved(t, p, ref)
	if r == nil || r.Value != value || r.Source != source {
		t.Fatalf("resolve %s: got %+v, want {%s %s}", ref, r, value, source)
	}
}

func expectUnresolved(t *testing.T, p credentials.CredentialProvider, ref credentials.CredentialRef) {
	t.Helper()
	if r := resolved(t, p, ref); r != nil {
		t.Fatalf("resolve %s: got %+v, want none", ref, r)
	}
}

func expectDescribe(t *testing.T, p credentials.CredentialProvider, ref credentials.CredentialRef, want credentials.CredentialInfo) {
	t.Helper()
	info, err := p.Describe(ref)
	if err != nil {
		t.Fatal(err)
	}
	if info != want {
		t.Fatalf("describe %s: got %+v, want %+v", ref, info, want)
	}
}

func expectText(t *testing.T, file, want string) {
	t.Helper()
	if got := readText(t, file); got != want {
		t.Fatalf("document text:\n got %q\nwant %q", got, want)
	}
}

func expectErr(t *testing.T, err error, pattern string) {
	t.Helper()
	if err == nil || !regexp.MustCompile(pattern).MatchString(err.Error()) {
		t.Fatalf("error %v does not match %s", err, pattern)
	}
}

// waitFor polls until check passes (vi.waitFor).
func waitFor(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// put stores one record outright; the seam offers only read-modify-write.
func put(p credentials.CredentialProvider, key credentials.CredentialKey, record *credentials.CredentialRecord) (*credentials.CredentialRecord, error) {
	return p.ModifyRecord(key, func(*credentials.CredentialRecord) (*credentials.CredentialRecord, error) { return record, nil })
}
