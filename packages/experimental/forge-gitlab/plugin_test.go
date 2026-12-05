// Port of DSH tests/plugin.spec.ts: the Loader row, the provider registration,
// the live host list, and the `glab` command registration.

package forgegitlab

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
	forgesession "github.com/zeokeel/zeokeel/packages/experimental/forge-session"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/settings/settings"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// mountPlugin mounts one plugin and fails when it does not activate.
func mountPlugin(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatalf("%s: %v", plugin.Name(), err)
	}
	return fiber
}

// activationError mounts one plugin and reports why it did not activate.
func activationError(t *testing.T, ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) error {
	t.Helper()
	fiber, err := ctx.Plugin(plugin, config)
	if err != nil {
		return err
	}
	if fiber.State() != cordis.Active {
		if failure := fiber.Error(); failure != nil {
			return failure
		}
		return errors.New("the plugin did not activate")
	}
	return nil
}

// forgeRoot is a fresh root with the forge registry mounted.
func forgeRoot(t *testing.T) (cordis.Context, *forge.ForgeService) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mountPlugin(t, root, &forge.Plugin{}, map[string]any{})
	root.WhenIdle()
	service, ok := cordis.Get(root, forge.Key)
	if !ok || service == nil {
		t.Fatal("the forge service is unavailable")
	}
	return root, service
}

func TestRegistersTheGitLabProviderForTheConfiguredHosts(t *testing.T) {
	root, service := forgeRoot(t)
	mountPlugin(t, root, &Plugin{}, map[string]any{"hosts": []any{"gitlab.com", "GitLab.Example.test"}})
	root.WhenIdle()
	ref, ok := service.ChangeRequestFromURL("https://gitlab.example.test/group/sub/app/-/merge_requests/6")
	if !ok {
		t.Fatal("the provider did not recognize the merge request URL")
	}
	want := forge.ChangeRequestRef{Repository: forge.ForgeRepository{Forge: "gitlab", Host: "gitlab.example.test",
		Owner: "group/sub", Name: "app"}, Number: 6}
	if ref != want {
		t.Errorf("ref = %+v; want %+v", ref, want)
	}
	description, ok := service.Describe("gitlab")
	if !ok || description.Label != "GitLab" || description.ChangeRequestNoun != forge.NounMergeRequest {
		t.Errorf("describe = %+v, %v", description, ok)
	}
}

func TestServesGitLabComByDefault(t *testing.T) {
	root, service := forgeRoot(t)
	mountPlugin(t, root, &Plugin{}, map[string]any{})
	root.WhenIdle()
	if repository, ok := service.RepositoryFromRemote("git@gitlab.com:group/app.git"); !ok ||
		repository != (forge.ForgeRepository{Forge: "gitlab", Host: "gitlab.com", Owner: "group", Name: "app"}) {
		t.Errorf("repository = %+v, %v", repository, ok)
	}
	if repository, ok := service.RepositoryFromRemote("git@gitlab.example.test:group/app.git"); ok {
		t.Errorf("repository = %+v; want none", repository)
	}
}

func TestUnregistersTheProviderWhenItsFiberIsDisposed(t *testing.T) {
	root, service := forgeRoot(t)
	fiber := mountPlugin(t, root, &Plugin{}, map[string]any{})
	root.WhenIdle()
	if _, ok := service.ChangeRequestFromURL("https://gitlab.com/group/app/-/merge_requests/1"); !ok {
		t.Fatal("the provider did not serve the merge request URL")
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	if _, ok := service.ChangeRequestFromURL("https://gitlab.com/group/app/-/merge_requests/1"); ok {
		t.Error("the provider still serves the merge request URL after disposal")
	}
}

func TestRefusesConfigurations(t *testing.T) {
	// The kernel reports a generic "invalid config"; the schema names the key.
	cases := []struct {
		config  map[string]any
		message string
		schema  bool
	}{
		{map[string]any{"glabCommand": "  "}, "forge-gitlab: glabCommand must not be empty", false},
		{map[string]any{"hosts": []any{}}, "$.hosts expected array length >= 1 but got 0", true},
		{map[string]any{"hosts": []any{"https://gitlab.com"}}, "$.hosts[0] expect string to match regexp", true},
		{map[string]any{"timeoutMs": 0}, "forge-gitlab: timeoutMs must be a positive integer no greater than 2147483647", false},
		{map[string]any{"timeoutMs": 2147483648}, "forge-gitlab: timeoutMs must be a positive integer no greater than 2147483647", false},
		{map[string]any{"maxOutputBytes": 0}, "forge-gitlab: maxOutputBytes must be a positive safe integer", false},
		{map[string]any{"maxReviewThreads": 1.5}, "forge-gitlab: maxReviewThreads must be a positive safe integer", false},
		{map[string]any{"maxCommits": 0}, "forge-gitlab: maxCommits must be a positive safe integer", false},
		{map[string]any{"statusBatchSize": 0}, "forge-gitlab: statusBatchSize must be a positive safe integer", false},
		{map[string]any{"maxConcurrentRequests": -1}, "forge-gitlab: maxConcurrentRequests must be a positive safe integer", false},
		{map[string]any{"maxCachedVersionBytes": float64(9007199254740992)}, "forge-gitlab: maxCachedVersionBytes must be a positive safe integer", false},
	}
	for _, entry := range cases {
		root, _ := forgeRoot(t)
		err := activationError(t, root, &Plugin{}, entry.config)
		if err == nil {
			t.Errorf("config %v: the plugin activated", entry.config)
			continue
		}
		if entry.schema {
			// The kernel reports a generic "invalid config"; the schema names the
			// key.
			if !strings.Contains(err.Error(), "invalid config") {
				t.Errorf("config %v: error = %v; want an invalid config", entry.config, err)
			}
			if _, schemaErr := ConfigSchema.Validate(entry.config); schemaErr == nil || !strings.Contains(schemaErr.Error(), entry.message) {
				t.Errorf("config %v: schema error = %v; want %q", entry.config, schemaErr, entry.message)
			}
			continue
		}
		// The activation error keeps the provider's own message.
		if !strings.Contains(errorText(err), entry.message) {
			t.Errorf("config %v: error = %v; want %q", entry.config, errorText(err), entry.message)
		}
		if resolved, resolveErr := resolveConfig(decodedConfig(t, entry.config)); resolveErr == nil ||
			!strings.Contains(resolveErr.Error(), entry.message) || resolved.glabCommand != "" {
			t.Errorf("config %v: resolve error = %v; want %q", entry.config, resolveErr, entry.message)
		}
	}
}

// decodedConfig decodes one config the way Activate does.
func decodedConfig(t *testing.T, config map[string]any) Config {
	t.Helper()
	validated, err := ConfigSchema.Validate(config)
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	var decoded Config
	if err := schemastery.Decode(validated, &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return decoded
}

// errorText renders an error and the errors it wraps.
func errorText(err error) string {
	parts := []string{}
	for current := err; current != nil; current = errors.Unwrap(current) {
		parts = append(parts, current.Error())
	}
	return strings.Join(parts, "\n")
}

func TestServesTheHostListALiveEditSets(t *testing.T) {
	root, service := forgeRoot(t)
	plugin := &Plugin{}
	mountPlugin(t, root, plugin, map[string]any{"hosts": []any{"gitlab.com"}})
	root.WhenIdle()
	if _, ok := service.RepositoryFromRemote("git@gitlab.example.test:group/app.git"); ok {
		t.Fatal("the provider served an unlisted host")
	}
	if plugin.hostsRef == nil {
		t.Fatal("the plugin holds no hosts reference")
	}
	// A loader config edit commits a new snapshot into the same reference and
	// then announces it.
	if err := plugin.hostsRef.UnmarshalJSON([]byte(`["gitlab.com","gitlab.example.test"]`)); err != nil {
		t.Fatal(err)
	}
	root.Emit("loader/volatile-update")
	root.WhenIdle()
	if repository, ok := service.RepositoryFromRemote("git@gitlab.example.test:group/app.git"); !ok ||
		repository.Host != "gitlab.example.test" {
		t.Errorf("repository = %+v, %v", repository, ok)
	}
	if repository, ok := service.RepositoryFromRemote("git@gitlab.com:group/app.git"); !ok || repository.Host != "gitlab.com" {
		t.Errorf("repository = %+v, %v", repository, ok)
	}
	if err := plugin.hostsRef.UnmarshalJSON([]byte(`["gitlab.com"]`)); err != nil {
		t.Fatal(err)
	}
	root.Emit("loader/volatile-update")
	root.WhenIdle()
	if _, ok := service.RepositoryFromRemote("git@gitlab.example.test:group/app.git"); ok {
		t.Error("the provider still serves the removed host")
	}
}

func TestKeepsServingItsPreviousHostsWhenAnotherProviderServesOne(t *testing.T) {
	root, service := forgeRoot(t)
	other, err := service.Register(root, &stubProvider{forgeName: "github", hosts: []string{"code.example.test"}})
	if err != nil {
		t.Fatal(err)
	}
	_ = other
	plugin := &Plugin{}
	mountPlugin(t, root, plugin, map[string]any{"hosts": []any{"gitlab.com"}})
	root.WhenIdle()
	if err := plugin.hostsRef.UnmarshalJSON([]byte(`["gitlab.com","code.example.test"]`)); err != nil {
		t.Fatal(err)
	}
	root.Emit("loader/volatile-update")
	root.WhenIdle()
	if repository, ok := service.RepositoryFromRemote("git@gitlab.com:group/app.git"); !ok || repository.Host != "gitlab.com" {
		t.Errorf("repository = %+v, %v", repository, ok)
	}
	if _, ok := service.ChangeRequestFromURL("https://code.example.test/group/app/-/merge_requests/1"); ok {
		t.Error("the gitlab provider serves another provider's host")
	}
}

func TestRefusesAHostAnotherProviderServes(t *testing.T) {
	root, service := forgeRoot(t)
	if _, err := service.Register(root, &stubProvider{forgeName: "github", hosts: []string{"code.example.test"}}); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	err := activationError(t, root, &Plugin{}, map[string]any{"hosts": []any{"code.example.test"}})
	want := `forge: host "code.example.test" is already served by the "github" provider`
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("error = %v; want %q", err, want)
	}
}

func TestKeepsItsOwnInstanceOffTheGeneratedSettingsPages(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	forms := settings.New(root)
	if _, err := root.Provide(settings.Key, forms); err != nil {
		t.Fatal(err)
	}
	mountPlugin(t, root, &forge.Plugin{}, map[string]any{})
	root.WhenIdle()
	fiber := mountPlugin(t, root, &Plugin{}, map[string]any{})
	root.WhenIdle()
	presentation, ok := forms.PresentationOf(fiber)
	if !ok || presentation.Auto == nil || *presentation.Auto {
		t.Fatalf("presentation = %+v, %v", presentation, ok)
	}
}

func TestRegistersTheGlabCommandsWhileForgeSessionRuns(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mountPlugin(t, root, session.Plugin{}, nil)
	mountPlugin(t, root, sp.Plugin{}, nil)
	if err := forge.ActivateWith(root, forge.ActivateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := forgesession.ActivateWith(root, forgesession.Config{DiscoveryTimeoutMs: 30_000}); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	fiber := mountPlugin(t, root, &Plugin{}, map[string]any{})
	root.WhenIdle()
	// The rule is registered while the plugin runs: an identical rule conflicts.
	conflict := mountConflictingRule(t, root)
	if conflict == nil || !strings.Contains(conflict.Error(), `conflicts with the registered rule "glab"`) {
		t.Fatalf("conflict = %v; want a rule conflict", conflict)
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	if err := mountConflictingRule(t, root); err != nil {
		t.Fatalf("the rule was not withdrawn: %v", err)
	}
}

// rulePlugin registers one command rule from its own fiber.
type rulePlugin struct {
	rule *forgesession.ForgeCommandRule
}

func (p *rulePlugin) Name() string     { return "forge-gitlab-test-rules" }
func (p *rulePlugin) Inject() []string { return []string{forgesession.ServiceName} }

func (p *rulePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	service, ok := cordis.Get(ctx, forgesession.Key)
	if !ok || service == nil {
		return errors.New("the forge session service is unavailable")
	}
	_, err := service.RegisterCommands(ctx, p.rule)
	return err
}

// mountConflictingRule tries to register the glab rule again and reports the
// activation error, if any.
func mountConflictingRule(t *testing.T, root cordis.Context) error {
	t.Helper()
	rule := *GLABCommandRules
	fiber, err := root.Plugin(&rulePlugin{rule: &rule}, nil)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err == nil {
		// Keep the winning registration mounted for the rest of the test.
		return nil
	}
	return err
}

// stubProvider is a provider of another forge family that serves its hosts and
// refuses every call.
type stubProvider struct {
	forgeName string
	hosts     []string
}

func (p *stubProvider) Forge() string                              { return p.forgeName }
func (p *stubProvider) Hosts() []string                            { return p.hosts }
func (p *stubProvider) Label() string                              { return "GitHub" }
func (p *stubProvider) ChangeRequestNoun() forge.ChangeRequestNoun { return forge.NounPullRequest }
func (p *stubProvider) MapRemote(string) (forge.ForgeRepository, bool) {
	return forge.ForgeRepository{}, false
}
func (p *stubProvider) ChangeRequestFromURL(string) (forge.ChangeRequestRef, bool) {
	return forge.ChangeRequestRef{}, false
}
func (p *stubProvider) ChangeRequestURL(forge.ChangeRequestRef) string { return "" }
func (p *stubProvider) Fetch(context.Context, []forge.ChangeRequestRef) (map[forge.ChangeRequestKey]forge.Result[forge.ChangeRequestSnapshot], error) {
	return nil, errors.New("not called")
}
func (p *stubProvider) FindByHead(context.Context, forge.ForgeRepository, string) ([]forge.ChangeRequestRef, error) {
	return nil, errors.New("not called")
}
func (p *stubProvider) Readiness(context.Context, string) (forge.ForgeReadiness, error) {
	return forge.ForgeReadiness{}, errors.New("not called")
}
func (p *stubProvider) MarkReady(context.Context, forge.ChangeRequestRef) (*forge.ForgeActionFailure, error) {
	return nil, errors.New("not called")
}
func (p *stubProvider) Merge(context.Context, forge.ChangeRequestRef, forge.MergeRequest) (*forge.ForgeActionFailure, error) {
	return nil, errors.New("not called")
}
func (p *stubProvider) Diff(context.Context, forge.ChangeRequestRef, string, *string) forge.Result[string] {
	return forge.Failed[string](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "not called"})
}
func (p *stubProvider) FileText(context.Context, forge.ChangeRequestRef, string, string) forge.Result[string] {
	return forge.Failed[string](forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "not called"})
}
func (p *stubProvider) FileURL(forge.ChangeRequestRef, string, string) string { return "" }

func TestPollsTheWatchesOfTheForgeServiceInStatusQueries(t *testing.T) {
	requirePOSIX(t)
	cases := []struct {
		label   string
		config  map[string]any
		batches [][]string
	}{
		{"one merge request each by default", map[string]any{}, [][]string{{"1"}, {"2"}, {"3"}}},
		{"the configured number of merge requests", map[string]any{"statusBatchSize": 2}, [][]string{{"1", "2"}, {"3"}}},
	}
	for _, entry := range cases {
		root := cordis.Root()
		mountPlugin(t, root, &forge.Plugin{}, map[string]any{})
		root.WhenIdle()
		command, record := recordingGitLab(t)
		config := map[string]any{"glabCommand": command, "hosts": []any{host}}
		for key, value := range entry.config {
			config[key] = value
		}
		mountPlugin(t, root, &Plugin{}, config)
		root.WhenIdle()
		service, ok := cordis.Get(root, forge.Key)
		if !ok || service == nil {
			t.Fatal("the forge service is unavailable")
		}
		var mu sync.Mutex
		mergeable := map[int]bool{}
		for _, number := range []int{1, 2, 3} {
			ref := merge(number)
			if _, err := service.Watch(root, ref, func(update forge.ChangeRequestUpdate) {
				if update.Snapshot == nil {
					return
				}
				mu.Lock()
				mergeable[ref.Number] = update.Snapshot.MergeReady
				mu.Unlock()
			}, nil); err != nil {
				t.Fatalf("Watch: %v", err)
			}
		}
		deadline := time.Now().Add(10 * time.Second)
		for {
			mu.Lock()
			filled := len(mergeable) == 3
			mu.Unlock()
			if filled {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: the watches were not polled", entry.label)
			}
			time.Sleep(20 * time.Millisecond)
		}
		mu.Lock()
		states := []bool{mergeable[1], mergeable[2], mergeable[3]}
		mu.Unlock()
		if !reflect.DeepEqual(states, []bool{true, true, true}) {
			t.Errorf("%s: mergeable = %v", entry.label, states)
		}
		got := record()
		sortStringSlices(got)
		if !reflect.DeepEqual(got, entry.batches) {
			t.Errorf("%s: batches = %v; want %v", entry.label, got, entry.batches)
		}
		if err := root.DisposeAll(); err != nil {
			t.Fatal(err)
		}
	}
}

// sortStringSlices orders batches by their first element.
func sortStringSlices(batches [][]string) {
	for index := 1; index < len(batches); index++ {
		for cursor := index; cursor > 0 && batches[cursor-1][0] > batches[cursor][0]; cursor-- {
			batches[cursor-1], batches[cursor] = batches[cursor], batches[cursor-1]
		}
	}
}

// recordingGitLab writes a `glab` that logs the merge request numbers of each
// status query and answers a mergeable merge request for each.
func recordingGitLab(t *testing.T) (string, func() [][]string) {
	t.Helper()
	root := t.TempDir()
	log := filepath.Join(root, "queries.log")
	node, err := json.Marshal(mergeRequestNodeJSON())
	if err != nil {
		t.Fatal(err)
	}
	response := `{"data":{"m0":{"mergeRequestsFfOnlyEnabled":false,"mergeRequest":` + string(node) +
		`},"m1":{"mergeRequestsFfOnlyEnabled":false,"mergeRequest":` + string(node) +
		`},"m2":{"mergeRequestsFfOnlyEnabled":false,"mergeRequest":` + string(node) + `}}}`
	script := strings.Join([]string{
		"#!/bin/sh",
		"if [ \"$2\" = graphql ]; then",
		"  body=$(cat)",
		"  printf '%s\\n' \"$body\" >> " + shellQuotePath(log),
		"  printf '%s' " + shellQuotePath(response),
		"  exit 0",
		"fi",
		"printf '[]'",
		"",
	}, "\n")
	command := filepath.Join(root, "glab")
	if err := os.WriteFile(command, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	record := func() [][]string {
		t.Helper()
		data, err := os.ReadFile(log)
		if err != nil {
			return nil
		}
		batches := [][]string{}
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if line == "" {
				continue
			}
			var body sentBody
			if err := json.Unmarshal([]byte(line), &body); err != nil {
				continue
			}
			numbers := []string{}
			for index := 0; ; index++ {
				value, present := body.Variables["i"+jsInt(index)]
				if !present {
					break
				}
				if text, ok := value.(string); ok {
					numbers = append(numbers, text)
				}
			}
			if len(numbers) > 0 {
				batches = append(batches, numbers)
			}
		}
		return batches
	}
	return command, record
}

// shellQuotePath quotes a literal for a POSIX shell.
func shellQuotePath(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}
