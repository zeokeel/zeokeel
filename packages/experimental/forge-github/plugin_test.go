// Port of DSH packages/experimental/forge-github/tests/plugin.spec.ts.

package forgegithub

import (
	"context"
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// forgeRoot starts a root with the forge registry.
func forgeRoot(t *testing.T) cordis.Context {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(&forge.Plugin{}, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	return root
}

// forgeService resolves the forge registry.
func forgeService(t *testing.T, root cordis.Context) *forge.ForgeService {
	t.Helper()
	service, ok := cordis.Get(root, forge.Key)
	if !ok || service == nil {
		t.Fatal("forge service is missing")
	}
	return service
}

// startPlugin activates the GitHub plugin.
func startPlugin(t *testing.T, root cordis.Context, config map[string]any) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(&Plugin{}, config)
	if err != nil {
		t.Fatal(err)
	}
	if fiber.State() != cordis.Active {
		t.Fatalf("plugin did not activate: %v", fiber.Error())
	}
	return fiber
}

func TestPluginRegistersTheProvider(t *testing.T) {
	root := forgeRoot(t)
	startPlugin(t, root, map[string]any{"hosts": []any{"github.com", "ghe.corp.example"}})
	service := forgeService(t, root)
	ref, ok := service.ChangeRequestFromURL("https://github.com/octo/demo/pull/1")
	if !ok || ref.Repository != demo || ref.Number != 1 {
		t.Fatalf("change request = %+v %v", ref, ok)
	}
	repository, ok := service.RepositoryFromRemote("git@ghe.corp.example:team/svc.git")
	if !ok || repository != enterprise {
		t.Fatalf("repository = %+v %v", repository, ok)
	}
}

func TestPluginServesGithubByDefault(t *testing.T) {
	root := forgeRoot(t)
	startPlugin(t, root, map[string]any{})
	service := forgeService(t, root)
	if _, ok := service.RepositoryFromRemote("https://github.com/octo/demo.git"); !ok {
		t.Fatal("github.com must map")
	}
	if _, ok := service.RepositoryFromRemote("https://ghe.corp.example/team/svc.git"); ok {
		t.Fatal("an unlisted host must not map")
	}
}

func TestPluginOffersViewerLists(t *testing.T) {
	root := forgeRoot(t)
	startPlugin(t, root, map[string]any{"hosts": []any{"github.com", "ghe.corp.example"}})
	sources := forgeService(t, root).ViewerSources()
	want := []forge.ForgeViewerSource{{Forge: "github",
		ForgeViewerCapability: forge.ForgeViewerCapability{Hosts: []string{"github.com", "ghe.corp.example"},
			Filters: ViewerFilters, MaxItems: 50}}}
	if !reflect.DeepEqual(sources, want) {
		t.Fatalf("sources = %+v", sources)
	}
}

func TestPluginUnregistersOnDispose(t *testing.T) {
	root := forgeRoot(t)
	fiber := startPlugin(t, root, map[string]any{})
	service := forgeService(t, root)
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := service.ChangeRequestFromURL("https://github.com/octo/demo/pull/1"); ok {
		t.Fatal("the provider must be withdrawn")
	}
}

func TestPluginRejectsInvalidConfigs(t *testing.T) {
	cases := []struct {
		config  map[string]any
		message string
	}{
		{map[string]any{"ghCommand": "  "}, "forge-github: ghCommand must not be empty"},
		{map[string]any{"hosts": []any{}}, "$.hosts expected array length >= 1 but got 0"},
		{map[string]any{"hosts": []any{"https://github.com"}}, "$.hosts[0] expect string to match regexp"},
		{map[string]any{"timeoutMs": 0}, "forge-github: timeoutMs must be a positive integer no greater than 2147483647"},
		{map[string]any{"timeoutMs": 2_147_483_648}, "forge-github: timeoutMs must be a positive integer no greater than 2147483647"},
		{map[string]any{"timeoutMs": 1.5}, "forge-github: timeoutMs must be a positive integer no greater than 2147483647"},
		{map[string]any{"maxOutputBytes": 1.5}, "forge-github: maxOutputBytes must be a positive safe integer"},
		{map[string]any{"maxOutputBytes": 0}, "forge-github: maxOutputBytes must be a positive safe integer"},
		{map[string]any{"maxOutputBytes": 9007199254740992}, "forge-github: maxOutputBytes must be a positive safe integer"},
		{map[string]any{"snapshotBatchSize": 0}, "forge-github: snapshotBatchSize must be a positive safe integer"},
		{map[string]any{"snapshotBatchSize": 2.5}, "forge-github: snapshotBatchSize must be a positive safe integer"},
		{map[string]any{"maxCommits": 0}, "forge-github: maxCommits must be a positive safe integer"},
		{map[string]any{"maxCommits": 2.5}, "forge-github: maxCommits must be a positive safe integer"},
		{map[string]any{"maxReviewThreads": 0}, "forge-github: maxReviewThreads must be a positive safe integer"},
		{map[string]any{"maxReviewThreads": 2.5}, "forge-github: maxReviewThreads must be a positive safe integer"},
		{map[string]any{"briefBatchSize": 0}, "forge-github: briefBatchSize must be a positive safe integer"},
		{map[string]any{"briefBatchSize": 2.5}, "forge-github: briefBatchSize must be a positive safe integer"},
		{map[string]any{"maxViewerItems": 0}, "forge-github: maxViewerItems must be a positive safe integer"},
		{map[string]any{"maxViewerItems": 101}, "forge-github: maxViewerItems must be no greater than 100"},
	}
	for _, entry := range cases {
		root := forgeRoot(t)
		err := (&Plugin{}).Activate(root, entry.config)
		if err == nil || !strings.Contains(err.Error(), entry.message) {
			t.Fatalf("%v: error = %v", entry.config, err)
		}
	}
}

func TestPluginAcceptsLargeOutputBudget(t *testing.T) {
	root := forgeRoot(t)
	startPlugin(t, root, map[string]any{"maxOutputBytes": 2_147_483_648.0})
	if _, ok := forgeService(t, root).RepositoryFromRemote("https://github.com/octo/demo.git"); !ok {
		t.Fatal("github.com must map")
	}
}

func TestConfigSchemaShape(t *testing.T) {
	value, err := ConfigSchema.Validate(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	object, ok := asObject(value)
	if !ok {
		t.Fatal("validated config is not an object")
	}
	want := map[string]any{"ghCommand": "gh", "timeoutMs": 30000.0, "maxOutputBytes": 8388608.0,
		"maxReviewThreads": 1000.0, "snapshotBatchSize": 8.0, "briefBatchSize": 25.0, "maxCommits": 250.0,
		"maxViewedFiles": 3000.0, "maxViewerItems": 50.0}
	for key, expected := range want {
		if object[key] != expected {
			t.Fatalf("%s = %v, want %v", key, object[key], expected)
		}
	}
	if !isHostDefault(object["hosts"]) {
		t.Fatalf("hosts = %v", object["hosts"])
	}
}

// isHostDefault reports whether the volatile host list holds github.com.
func isHostDefault(value any) bool {
	ref, ok := value.(interface{ Get() any })
	if !ok {
		return false
	}
	hosts, ok := ref.Get().([]any)
	if !ok || len(hosts) != 1 {
		return false
	}
	return hosts[0] == "github.com"
}

func TestLiveHostEditReplacesTheProvider(t *testing.T) {
	root := forgeRoot(t)
	instance, _, err := loader.Start(root, loader.Options{
		Lookup:   registry.Lookup,
		Builtins: map[string]registry.Factory{"group": loader.NewGroup},
	})
	if err != nil {
		t.Fatal(err)
	}
	rows := []any{map[string]any{"id": "forge-github", "name": PackageName,
		"config": map[string]any{"hosts": []any{"github.com"}}}}
	if err := instance.Mount([]loader.EntryOptions{{"id": "plugins", "name": "cordis:group", "group": true, "config": rows}}); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	service := forgeService(t, root)
	if _, ok := service.RepositoryFromRemote("https://ghe.corp.example/team/svc.git"); ok {
		t.Fatal("an unlisted host must not map")
	}
	group, err := instance.ResolveGroup("plugins")
	if err != nil {
		t.Fatal(err)
	}
	next := []any{map[string]any{"id": "forge-github", "name": PackageName,
		"config": map[string]any{"hosts": []any{"github.com", "ghe.corp.example"}}}}
	if err := group.Update(next); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	if _, ok := service.RepositoryFromRemote("https://ghe.corp.example/team/svc.git"); !ok {
		t.Fatal("the live edit must be served")
	}
	if _, ok := service.RepositoryFromRemote("https://github.com/octo/demo.git"); !ok {
		t.Fatal("github.com must still be served")
	}
	if err := group.Update([]any{map[string]any{"id": "forge-github", "name": PackageName,
		"config": map[string]any{"hosts": []any{"github.com"}}}}); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	if _, ok := service.RepositoryFromRemote("https://ghe.corp.example/team/svc.git"); ok {
		t.Fatal("the removed host must stop being served")
	}
}

// otherProvider is a provider of the `gitlab` family that serves one host and
// answers nothing.
type otherProvider struct{ hosts []string }

func (p *otherProvider) Forge() string                              { return "gitlab" }
func (p *otherProvider) Hosts() []string                            { return p.hosts }
func (p *otherProvider) Label() string                              { return "GitLab" }
func (p *otherProvider) ChangeRequestNoun() forge.ChangeRequestNoun { return forge.NounMergeRequest }
func (*otherProvider) MapRemote(string) (forge.ForgeRepository, bool) {
	return forge.ForgeRepository{}, false
}
func (*otherProvider) ChangeRequestFromURL(string) (forge.ChangeRequestRef, bool) {
	return forge.ChangeRequestRef{}, false
}
func (*otherProvider) ChangeRequestURL(forge.ChangeRequestRef) string { return "" }
func (*otherProvider) Fetch(context.Context, []forge.ChangeRequestRef) (map[forge.ChangeRequestKey]forge.Result[forge.ChangeRequestSnapshot], error) {
	return nil, nil
}
func (*otherProvider) FindByHead(context.Context, forge.ForgeRepository, string) ([]forge.ChangeRequestRef, error) {
	return nil, nil
}
func (*otherProvider) Readiness(context.Context, string) (forge.ForgeReadiness, error) {
	return forge.ForgeReadiness{}, nil
}
func (*otherProvider) MarkReady(context.Context, forge.ChangeRequestRef) (*forge.ForgeActionFailure, error) {
	return nil, nil
}
func (*otherProvider) Merge(context.Context, forge.ChangeRequestRef, forge.MergeRequest) (*forge.ForgeActionFailure, error) {
	return nil, nil
}
func (*otherProvider) Diff(context.Context, forge.ChangeRequestRef, string, *string) forge.Result[string] {
	return forge.Read("")
}
func (*otherProvider) FileText(context.Context, forge.ChangeRequestRef, string, string) forge.Result[string] {
	return forge.Read("")
}
func (*otherProvider) FileURL(forge.ChangeRequestRef, string, string) string { return "" }

func TestLiveHostEditKeepsPreviousHostsWhenOneIsServed(t *testing.T) {
	root := forgeRoot(t)
	service := forgeService(t, root)
	if _, err := service.Register(root, &otherProvider{hosts: []string{"code.example.test"}}); err != nil {
		t.Fatal(err)
	}
	instance, _, err := loader.Start(root, loader.Options{
		Lookup:   registry.Lookup,
		Builtins: map[string]registry.Factory{"group": loader.NewGroup},
	})
	if err != nil {
		t.Fatal(err)
	}
	rows := []any{map[string]any{"id": "forge-github", "name": PackageName,
		"config": map[string]any{"hosts": []any{"github.com"}}}}
	if err := instance.Mount([]loader.EntryOptions{{"id": "plugins", "name": "cordis:group", "group": true, "config": rows}}); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	group, err := instance.ResolveGroup("plugins")
	if err != nil {
		t.Fatal(err)
	}
	conflicting := []any{map[string]any{"id": "forge-github", "name": PackageName,
		"config": map[string]any{"hosts": []any{"github.com", "code.example.test"}}}}
	if err := group.Update(conflicting); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	if _, ok := service.RepositoryFromRemote("https://github.com/octo/demo.git"); !ok {
		t.Fatal("the previous hosts must keep being served")
	}
	if _, ok := service.ChangeRequestFromURL("https://code.example.test/octo/demo/pull/1"); ok {
		t.Fatal("the gitlab host must not be served by the GitHub provider")
	}
}
