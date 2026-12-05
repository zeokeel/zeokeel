// Port of DSH packages/connector/upstream-skills/tests/service.spec.ts
// (selected cases: Config, configured directory, entry validation, download
// and listing, failover, digest refusal, shared waits, abort, duplicate
// registration, withdrawal, and profile pins).

package upstreamskills

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
)

const (
	entryText = "---\nname: vendor\ndescription: Vendor plugin guides.\n---\n\n# Vendor\n\nOpen `skills/alpha/SKILL.md`.\n"
	body      = "# Vendor\n\nOpen `skills/alpha/SKILL.md`."
	// base is the HTTPS prefix the Service downloads from; the tests send its
	// requests to the local archive host.
	base = "https://skills.test"
)

type world struct {
	t       *testing.T
	root    cordis.Context
	service *UpstreamSkills
	host    *archiveHost
	home    string
	entry   string
	set     UpstreamSkillSet
}

func newWorld(t *testing.T, config map[string]any, profile *appboot.ProfileContext) *world {
	t.Helper()
	w := &world{t: t, host: startHost(t), home: t.TempDir(), set: pin(kept)}
	t.Setenv(homepaths.DshHomeEnv, w.home)
	w.entry = filepath.Join(t.TempDir(), "SKILL.md")
	if err := os.WriteFile(w.entry, []byte(entryText), 0o644); err != nil {
		t.Fatal(err)
	}
	w.root = cordis.Root()
	t.Cleanup(func() { _ = w.root.DisposeAll() })
	if profile != nil {
		if _, err := w.root.Provide(appboot.ProfileContextKey, profile); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.root.Plugin(skill.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	if config == nil {
		config = map[string]any{}
	}
	if _, ok := config["skillsUrls"]; !ok {
		config["skillsUrls"] = []any{base}
	}
	if _, ok := config["skillsTimeoutMs"]; !ok {
		config["skillsTimeoutMs"] = 10_000
	}
	fiber, err := w.root.Plugin(Plugin{}, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	w.service, _ = cordis.Get(w.root, Key)
	return w
}

func (w *world) register(ctx cordis.Context, skillsDir string) (*UpstreamSkillsHandle, error) {
	return w.service.Register(ctx, UpstreamSkillsRegistration{Name: "vendor", Entry: w.entry, Set: w.set, SkillsDir: skillsDir})
}

func (w *world) published() string {
	return filepath.Join(w.home, "cache", "vendor", "skills-"+w.set.Sha256[:16])
}

func (w *world) names() []string {
	registry, _ := cordis.Get(w.root, skill.Key)
	list, err := registry.List(skill.SkillViewOptions{})
	if err != nil {
		w.t.Fatal(err)
	}
	out := []string{}
	for _, s := range list {
		out = append(out, s.Name)
	}
	return out
}

func (w *world) definition() *skill.SkillDefinition {
	registry, _ := cordis.Get(w.root, skill.Key)
	d, _ := registry.Get("vendor", skill.SkillViewOptions{})
	return d
}

func eventually(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestConfigDefaultsAndValidatesPrefixes(t *testing.T) {
	options, err := ParseOptions(nil)
	if err != nil || !reflect.DeepEqual(options, Options{SkillsURLs: []string{"https://codeload.github.com"}, SkillsTimeoutMs: 120_000}) {
		t.Fatal(options, err)
	}
	for _, bad := range []string{"http://codeload.github.com", "https://user@host", "https://host/?q", "https://host/#f", "https://a b"} {
		if _, err := ParseOptions(map[string]any{"skillsUrls": []any{bad}}); err == nil || !strings.Contains(err.Error(), "is not an HTTPS URL without credentials, a query, or a fragment") {
			t.Errorf("%s: %v", bad, err)
		}
	}
	if _, err := ParseOptions(map[string]any{"skillsUrls": []any{}}); err == nil {
		t.Error("empty skillsUrls accepted")
	}
}

func TestListsTheEntryOverAConfiguredSkillsDirectory(t *testing.T) {
	w := newWorld(t, nil, nil)
	dir := t.TempDir()
	handle, err := w.register(w.root, dir)
	if err != nil {
		t.Fatal(err)
	}
	if handle.Directory != dir || !handle.Installed() {
		t.Fatal(handle.Directory)
	}
	if got := w.names(); !reflect.DeepEqual(got, []string{"vendor"}) {
		t.Fatal(got)
	}
	d := w.definition()
	if d == nil || d.Content != body || d.ResourceBase.Path != dir || d.Source != "bundled" {
		t.Fatalf("%+v", d)
	}
	if err := handle.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(dir)
	err = handle.Install(context.Background())
	mustFail(t, err, "vendor: skillsDir "+dir+" is not a directory; set it to a directory holding the files of skills at their repository paths")
	if len(w.host.requests) != 0 {
		t.Fatal(w.host.requests)
	}
	missing := filepath.Join(t.TempDir(), "missing")
	_, err = w.service.Register(w.root, UpstreamSkillsRegistration{Name: "other", Entry: w.entry, Set: w.set, SkillsDir: missing})
	mustFail(t, err, "other: skillsDir "+missing+" is not a directory")
}

func TestNamesAnEntryWithoutFrontmatter(t *testing.T) {
	w := newWorld(t, nil, nil)
	for _, text := range []string{"# no frontmatter\n", "---\nname: Bad Name\ndescription: d\n---\n", "---\nname: vendor\n---\n"} {
		if err := os.WriteFile(w.entry, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := w.register(w.root, "")
		mustFail(t, err, "vendor: "+w.entry+" needs YAML frontmatter with a skill name and a description")
	}
}

func TestDownloadsAtLoadAndListsOncePublished(t *testing.T) {
	w := newWorld(t, nil, nil)
	w.host.route(archivePath(w.set.UpstreamSkillSelection, ""), serve(repository(t, kept)))
	handle, err := w.register(w.root, "")
	if err != nil {
		t.Fatal(err)
	}
	if handle.Directory != w.published() {
		t.Fatal(handle.Directory)
	}
	if err := handle.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	for path, content := range kept {
		data, err := os.ReadFile(filepath.Join(append([]string{w.published()}, strings.Split(path, "/")...)...))
		if err != nil || string(data) != content {
			t.Fatal(path, err)
		}
	}
	if got := w.names(); !reflect.DeepEqual(got, []string{"vendor"}) {
		t.Fatal(got)
	}
	// No staging directory is left behind.
	entries, _ := os.ReadDir(filepath.Dir(w.published()))
	if len(entries) != 1 {
		t.Fatal(entries)
	}
}

func TestTriesTheNextSkillsURLAndRefusesADifferentDigest(t *testing.T) {
	w := newWorld(t, map[string]any{"skillsUrls": []any{base + "/broken", base + "/mirror"}}, nil)
	w.host.route(archivePath(w.set.UpstreamSkillSelection, "/mirror"), serve(repository(t, kept)))
	handle, err := w.register(w.root, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := handle.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	w2 := newWorld(t, nil, nil)
	changed := map[string]string{}
	for k, v := range kept {
		changed[k] = v
	}
	changed["skills/beta/SKILL.md"] = "# Changed\n"
	w2.host.route(archivePath(w2.set.UpstreamSkillSelection, ""), serve(repository(t, changed)))
	handle2, err := w2.register(w2.root, "")
	if err != nil {
		t.Fatal(err)
	}
	err = handle2.Install(context.Background())
	mustFail(t, err, "could not download the upstream skills of vendor/skills-repo at "+selection.Commit+" from any skills URL")
	if handle2.Installed() || len(w2.names()) != 0 {
		t.Fatal("published a mismatching set")
	}
}

func TestEveryCallerWaitsForTheOneDownloadAndAbortStopsIt(t *testing.T) {
	w := newWorld(t, nil, nil)
	gate := make(chan struct{})
	archive := repository(t, kept)
	w.host.route(archivePath(w.set.UpstreamSkillSelection, ""), func(rw http.ResponseWriter, r *http.Request) {
		select {
		case <-gate:
		case <-r.Context().Done():
			return
		}
		serve(archive)(rw, r)
	})
	handle, err := w.register(w.root, "")
	if err != nil {
		t.Fatal(err)
	}
	// A waiting caller that aborts stops the download.
	signal, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("stop")
	go func() { time.Sleep(50 * time.Millisecond); cancel(reason) }()
	if err := handle.Install(signal); !errors.Is(err, reason) {
		t.Fatal(err)
	}
	// The next callers share one download.
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- handle.Install(context.Background()) }()
	}
	time.Sleep(50 * time.Millisecond)
	close(gate)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if len(w.host.requests) != 2 {
		t.Fatal(w.host.requests)
	}
}

func TestRefusesASecondRegistrationAndWithdrawsWithThePlugin(t *testing.T) {
	w := newWorld(t, nil, nil)
	dir := t.TempDir()
	var handle *UpstreamSkillsHandle
	fiber, err := w.root.Plugin(pluginFunc(func(ctx cordis.Context) error {
		var err error
		handle, err = w.register(ctx, dir)
		return err
	}), nil)
	if err != nil || fiber.State() != cordis.Active {
		t.Fatal(err, fiber.Error())
	}
	if _, err := w.register(w.root, dir); err == nil {
		t.Fatal("second registration accepted")
	}
	if got := w.names(); !reflect.DeepEqual(got, []string{"vendor"}) {
		t.Fatal(got)
	}
	_ = fiber.Dispose()
	if got := w.names(); len(got) != 0 {
		t.Fatal(got)
	}
	if err := handle.Install(context.Background()); err != nil {
		// Installed directories answer at once even after withdrawal (DSH: installed() first).
		t.Fatal(err)
	}
	other, err := w.register(w.root, "")
	if err != nil {
		t.Fatal(err)
	}
	other.Dispose()
	mustFail(t, other.Install(context.Background()), `skill provider "vendor" disposed`)
}

type pluginFunc func(cordis.Context) error

func (pluginFunc) Name() string                                        { return "test-plugin" }
func (pluginFunc) Inject() []string                                    { return []string{ServiceName} }
func (p pluginFunc) Activate(ctx cordis.Context, _ cordis.Value) error { return p(ctx) }

func TestProfilePinsReplaceTheEarlierOnes(t *testing.T) {
	profileHome := t.TempDir()
	w := newWorld(t, nil, &appboot.ProfileContext{Name: "web", Home: profileHome})
	pins := filepath.Join(profileHome, "cache", "vendor", "web")
	earlier := filepath.Join(pins, "skills-0123456789abcdef")
	other := filepath.Join(pins, "notes")
	for _, d := range []string{earlier, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w.host.route(archivePath(w.set.UpstreamSkillSelection, ""), serve(repository(t, kept)))
	handle, err := w.register(w.root, "")
	if err != nil {
		t.Fatal(err)
	}
	if handle.Directory != filepath.Join(pins, "skills-"+w.set.Sha256[:16]) {
		t.Fatal(handle.Directory)
	}
	if err := handle.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { _, err := os.Stat(earlier); return os.IsNotExist(err) })
	if _, err := os.Stat(other); err != nil {
		t.Fatal("deleted a non-pin directory")
	}
}
