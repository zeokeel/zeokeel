// Port of DSH packages/settings/settings/tests/configuration.spec.ts
// (cases that do not need dsh-agent-default-model or dsh-hmr).

package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"gopkg.in/yaml.v3"

	z "github.com/zeokeel/zeokeel/third_party/schemastery"
)

func expectErr(t *testing.T, err error, contains string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), contains) {
		t.Fatalf("error %v, want %q", err, contains)
	}
}

func expectValue(t *testing.T, row *SettingsDescriptor, want any) {
	t.Helper()
	if row == nil {
		t.Fatal("no row")
	}
	// The view carries the row's member order as an ordered object (D12), so a
	// comparison flattens it first; the expected value stays a plain map.
	if !reflect.DeepEqual(PlainConfig(row.Value), want) {
		t.Fatalf("value %#v, want %#v", row.Value, want)
	}
}

func parseYAML(t *testing.T, text string) any {
	var out any
	must(t, yaml.Unmarshal([]byte(text), &out))
	data, _ := json.Marshal(out)
	var normalized any
	_ = json.Unmarshal(data, &normalized)
	return normalized
}

func TestIsolatesInstancesAndRedacts(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	before := f.read()
	first := f.row("first", true)
	expectValue(t, first, map[string]any{"count": 2.0, "list": []any{}})
	if !reflect.DeepEqual(first.Secrets[0], RedactedSecret{Path: []string{"token"}, Set: true}) {
		t.Fatal(first.Secrets)
	}
	data, _ := json.Marshal(first)
	if strings.Contains(string(data), "private") {
		t.Fatal(string(data))
	}
	if err := f.forms.Update("first", map[string]any{"count": 0.0}, nil); err == nil {
		t.Fatal("count 0 accepted")
	}
	expectErr(t, f.forms.Update("first", map[string]any{"ordinary": "changed"}, nil), "not volatile")
	if f.read() != before {
		t.Fatal("patch changed")
	}
	must(t, f.forms.Update("first", map[string]any{"count": 5}, nil))
	expectValue(t, f.row("first", true), map[string]any{"count": 5.0, "list": []any{}})
	expectValue(t, f.row("second", true), map[string]any{"count": 2.0, "list": []any{}})
	must(t, f.forms.Mutate("first", []SettingsPathOp{{Op: "unset", Path: []string{"count"}}}, nil))
	expectValue(t, f.row("first", true), map[string]any{"count": 2.0, "list": []any{}})
}

func TestSerializesWritesAndRefusesStaleRevisions(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	revision := f.row("first", false).Revision
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, count := range []float64{7, 8} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = f.forms.Update("first", map[string]any{"count": count}, &revision)
		}()
	}
	wg.Wait()
	if (errs[0] == nil) == (errs[1] == nil) {
		t.Fatalf("results %v", errs)
	}
	before := f.row("first", false).Revision
	must(t, os.WriteFile(f.profile.PatchPath, []byte(`[{"id":"first","config":{"ordinary":"fixed","count":9}}]`), 0o644))
	err := f.forms.Update("first", map[string]any{"count": 10.0}, &before)
	expectErr(t, err, "changed since it was read")
	var conflict *SettingsConflictError
	if !errors.As(err, &conflict) || conflict.Code() != "SETTINGS_CONFLICT" {
		t.Fatal(err)
	}
	expectValue(t, f.row("first", false), map[string]any{"count": 9.0, "list": []any{}})
}

func TestPreservesExpressions(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	must(t, os.WriteFile(f.profile.PatchPath, []byte("- id: first\n  config:\n    ordinary: !!js \"'expression-value'\"\n    count: 3\n- id: second\n  config:\n    ordinary: !!js \"'untouched-expression'\"\n"), 0o644))
	must(t, f.forms.Update("first", map[string]any{"count": 4.0}, nil))
	saved := f.read()
	if !strings.Contains(saved, "!!js") || !strings.Contains(saved, "expression-value") {
		t.Fatal(saved)
	}
	f.stop()
	f.start()
	if !f.started("expression-value") || !f.started("untouched-expression") {
		t.Fatal("expressions not evaluated at activation")
	}
	expectValue(t, f.row("first", false), map[string]any{"count": 4.0, "list": []any{}})
}

func TestArrayEditsKeepRedactedSecrets(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	must(t, f.forms.Update("first", map[string]any{"list": []any{map[string]any{"name": "first", "token": "hidden"}}}, nil))
	must(t, f.forms.Mutate("first", []SettingsPathOp{
		{Op: "set", Path: []string{"list", "0", "name"}, Value: "renamed"},
		{Op: "set", Path: []string{"list", "1"}, Value: map[string]any{"name": "second"}},
	}, nil))
	list := PlainConfig(f.row("first", false).Value).(map[string]any)["list"]
	if !reflect.DeepEqual(list, []any{map[string]any{"name": "renamed", "token": "hidden"}, map[string]any{"name": "second"}}) {
		t.Fatal(list)
	}
	must(t, f.forms.Mutate("first", []SettingsPathOp{{Op: "unset", Path: []string{"list", "1"}}}, nil))
	if list := PlainConfig(f.row("first", true).Value).(map[string]any)["list"]; !reflect.DeepEqual(list, []any{map[string]any{"name": "renamed"}}) {
		t.Fatal(list)
	}
	expectErr(t, f.forms.Mutate("first", []SettingsPathOp{{Op: "unset", Path: []string{"ordinary"}}}, nil), "not volatile")
}

func TestReplaceResetsWithoutPinningDefaults(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	must(t, f.forms.Update("first", map[string]any{"count": 7.0, "list": []any{map[string]any{"name": "custom"}}}, nil))
	must(t, f.forms.Replace("first", map[string]any{}, nil))
	expectValue(t, f.row("first", false), map[string]any{"count": 2.0, "token": "private", "list": []any{}})
	if got := parseYAML(t, f.read()); !reflect.DeepEqual(got, []any{}) {
		t.Fatal(f.read())
	}
	must(t, f.forms.Update("first", map[string]any{"count": 9.0}, nil))
	must(t, f.forms.Mutate("first", []SettingsPathOp{{Op: "unset", Path: []string{}}}, nil))
	if got := parseYAML(t, f.read()); !reflect.DeepEqual(got, []any{}) {
		t.Fatal(f.read())
	}
}

func TestRejectsNonJSONAndInvalidPaths(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	before := f.read()
	circular := []any{nil}
	circular[0] = circular
	object := map[string]any{}
	object["self"] = object
	type custom struct{}
	for _, value := range []any{math.NaN(), math.Inf(1), func() {}, custom{}, circular, object, make(chan int)} {
		expectErr(t, f.forms.Update("first", map[string]any{"count": value}, nil), "Config")
	}
	if f.read() != before {
		t.Fatal("patch changed")
	}
	must(t, f.forms.Update("first", map[string]any{"list": []any{map[string]any{"name": "one"}}}, nil))
	for _, path := range [][]string{{"list", "-1"}, {"list", "2"}, {"list", "1", "name"}} {
		expectErr(t, f.forms.Mutate("first", []SettingsPathOp{{Op: "set", Path: path, Value: "x"}}, nil), "out of range")
	}
	expectErr(t, f.forms.Mutate("first", []SettingsPathOp{{Op: "unset", Path: []string{"list", "1"}}}, nil), "out of range")
	expectErr(t, f.forms.Mutate("first", []SettingsPathOp{{Op: "set", Path: []string{}, Value: []any{}}}, nil), "plain object")
	expectErr(t, f.forms.Update("first", []any{}, nil), "non-plain root")
}

func TestRefusesMissingAndOrdinaryEntries(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	expectErr(t, f.forms.Update("missing", map[string]any{}, nil), "No configurable")
	expectErr(t, f.forms.Update("config-editor", map[string]any{}, nil), "No configurable")
	ordinary := newFixture(t, fixtureOptions{schema: z.Object(z.Field("ordinary", z.String()))})
	expectErr(t, ordinary.forms.Update("first", map[string]any{}, nil), "no volatile fields")
	if ordinary.row("first", false) != nil {
		t.Fatal("ordinary-only form described")
	}
}

func TestNestedFieldsKeepOrdinarySiblings(t *testing.T) {
	schema := z.Object(
		z.Field("ordinary", z.String()),
		z.Field("nested", z.Object(z.Field("fixed", z.String().Default("fixed")), z.Field("live", z.Number().Default(3.0).Volatile()))),
		z.Field("count", z.Number().Default(2.0).Volatile()),
	)
	f := newFixture(t, fixtureOptions{schema: schema})
	must(t, f.forms.Update("first", map[string]any{"nested": map[string]any{"live": 8.0}, "count": 7.0}, nil))
	expectValue(t, f.row("first", false), map[string]any{"nested": map[string]any{"live": 8.0}, "count": 7.0})
	expectErr(t, f.forms.Update("first", map[string]any{"nested": map[string]any{"fixed": "different"}}, nil), "not volatile")
	must(t, f.forms.Replace("first", map[string]any{}, nil))
	expectValue(t, f.row("first", false), map[string]any{"nested": map[string]any{"live": 3.0}, "count": 2.0})
}

func TestRemovedFormInvalidatesOnce(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	original := f.row("first", false)
	var mu sync.Mutex
	var updates []string
	_, err := f.root.On(EventDocumentUpdated, func(args []cordis.Value) cordis.EventResult {
		mu.Lock()
		defer mu.Unlock()
		if args[0] == "first" {
			updates = append(updates, fmt.Sprint(args[0], args[1]))
		}
		return cordis.Continue()
	})
	must(t, err)
	must(t, os.WriteFile(f.profile.PatchPath, []byte("- id: first\n  disabled: true\n"), 0o644))
	expectErr(t, f.forms.Update("first", map[string]any{"count": 8.0}, nil), "no longer configurable")
	if f.row("first", false) != nil {
		t.Fatal("disabled form described")
	}
	f.describe(false)
	f.root.WhenIdle()
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(updates, []string{fmt.Sprint("first", original.Revision+1)}) {
		t.Fatal(updates)
	}
}

func TestDictionaryKeysAndOptionalContainers(t *testing.T) {
	f := newFixture(t, fixtureOptions{schema: z.Object(
		z.Field("bag", z.Any().Volatile()),
		z.Field("providers", z.Dict(z.Object(z.Field("endpoint", z.String()))).Volatile()),
	)})
	must(t, f.forms.Mutate("first", []SettingsPathOp{
		{Op: "set", Path: []string{"bag", "key"}, Value: "value"},
		{Op: "set", Path: []string{"providers", "one", "endpoint"}, Value: "https://example.test"},
	}, nil))
	expectValue(t, f.row("first", false), map[string]any{
		"bag": map[string]any{"key": "value"}, "providers": map[string]any{"one": map[string]any{"endpoint": "https://example.test"}},
	})
	must(t, f.forms.Mutate("first", []SettingsPathOp{{Op: "unset", Path: []string{"bag", "missing", "nested", "key"}}}, nil))
}

func TestRestoresInheritedSecret(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	must(t, f.forms.Update("first", map[string]any{"token": "changed"}, nil))
	must(t, f.forms.Mutate("first", []SettingsPathOp{{Op: "unset", Path: []string{"token"}}}, nil))
	if PlainConfig(f.row("first", false).Value).(map[string]any)["token"] != "private" {
		t.Fatal(f.row("first", false).Value)
	}
	data, _ := json.Marshal(f.describe(true))
	if strings.Contains(string(data), "private") {
		t.Fatal(string(data))
	}
}

func TestPresentationPolicy(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	owner := f.entry("first").Fiber()
	if !f.row("first", false).AutoGenerate || !f.row("second", false).AutoGenerate {
		t.Fatal("default policy")
	}
	dispose, err := f.forms.Configure(Presentation{Auto: Bool(false)}, owner)
	must(t, err)
	if f.row("first", false).AutoGenerate || !f.row("second", false).AutoGenerate {
		t.Fatal("policy not applied to only the caller")
	}
	_, err = f.forms.Configure(Presentation{Auto: Bool(true)}, owner)
	expectErr(t, err, "already configured")
	must(t, f.forms.Update("first", map[string]any{"count": 4.0}, nil))
	dispose()
	if !f.row("first", false).AutoGenerate {
		t.Fatal("policy not withdrawn")
	}
	disposeNext, err := f.forms.Configure(Presentation{Auto: Bool(false)}, owner)
	must(t, err)
	dispose()
	if f.row("first", false).AutoGenerate {
		t.Fatal("stale disposer withdrew the new policy")
	}
	disposeNext()
}

func TestPresentationHelperFollowsSettings(t *testing.T) {
	f := newFixture(t, fixtureOptions{apply: func(ctx cordis.Context, _ map[string]any) error {
		return ConfigurePresentation(ctx, Presentation{Auto: Bool(false)})
	}})
	waitFor(t, func() error {
		if row := f.row("first", false); row == nil || row.AutoGenerate {
			return errPending
		}
		return nil
	})
}

func TestImportsLegacySettingsDocument(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	f.stop()
	legacy := filepath.Join(f.home, "settings.yaml")
	must(t, os.WriteFile(legacy, []byte("second:\n  count: 6\nfirst:\n  ordinary: rejected\nmissing:\n  count: 1\n"), 0o644))
	f.start()
	waitFor(t, func() error {
		if _, err := os.Stat(legacy + ".imported"); err != nil {
			return err
		}
		for _, record := range f.root.Logger().Service().Records() {
			if strings.HasPrefix(record.Message, "settings: imported ") {
				return nil
			}
		}
		return errPending
	})
	if row := f.row("second", false); PlainConfig(row.Value).(map[string]any)["count"] != 6.0 {
		t.Fatal(row.Value)
	}
	if _, err := os.Stat(legacy); err == nil {
		t.Fatal("legacy document kept")
	}
	expectValue(t, f.row("first", true), map[string]any{"count": 2.0, "list": []any{}})
	data, _ := os.ReadFile(legacy + ".imported")
	if !strings.Contains(string(data), "rejected") {
		t.Fatal(string(data))
	}
}

func TestDescribesProfileOnlyRequiredField(t *testing.T) {
	f := newFixture(t, fixtureOptions{schema: z.Object(
		z.Field("ordinary", z.String()),
		z.Field("required", z.String().Required()),
		z.Field("count", z.Number().Default(2.0).Volatile()),
	)})
	f.stop()
	must(t, os.WriteFile(f.profile.PatchPath, []byte(`[{"id":"first","config":{"required":"profile","count":4}}]`), 0o644))
	f.start()
	first := f.row("first", false)
	expectValue(t, first, map[string]any{"count": 4.0})
	if !reflect.DeepEqual(PlainConfig(first.Base), map[string]any{}) {
		t.Fatal(first.Base)
	}
}

func TestWireViewShape(t *testing.T) {
	f := newFixture(t, fixtureOptions{schema: z.Object(z.Field("enabled", z.Boolean().Default(true).Volatile()))})
	view := ViewOf(*f.row("first", true))
	data, _ := json.Marshal(view)
	var keys []string
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	_, _ = decoder.Token()
	for decoder.More() {
		key, _ := decoder.Token()
		keys = append(keys, key.(string))
		var skip json.RawMessage
		_ = decoder.Decode(&skip)
	}
	if strings.Join(keys, ",") != "ns,autoGenerate,schema,value,base,user,applies,secrets,revision" {
		t.Fatal(string(data))
	}
	if !strings.Contains(string(data), `"value":{"enabled":true},"base":{"enabled":true},"user":{},"applies":"live","secrets":[],"revision":0`) {
		t.Fatal(string(data))
	}
}

// TestInvalidateSurvivesAnInactiveOwner covers the crash the desktop shell hit:
// `invalidate` schedules a describe pass in a goroutine that can outlive its
// owner, and `ctx.Fiber()` reports nil for a context without a fiber (the
// kernel returns nil, not a zero Fiber). Reading `.State()` through it is the
// nil dereference; the refresh must return instead.
func TestInvalidateSurvivesAnInactiveOwner(t *testing.T) {
	_ = newFixture(t, fixtureOptions{})
	detached := New(cordis.Context{})
	if detached.ctx.Fiber() != nil {
		t.Fatal("the detached context unexpectedly has a fiber")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("invalidate panicked: %v", r)
			}
		}()
		detached.invalidate()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("invalidate did not return")
	}
}
