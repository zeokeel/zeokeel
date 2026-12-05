// Ports of DSH scripts/cordis-entry-commit.spec.ts ("Include patch data
// ownership") plus the documented patch semantics of vendor/include.
package include

import (
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/third_party/loader"
)

type warnings []string

func (w *warnings) warn(format string, args ...any) {
	*w = append(*w, FormatWarn(format, args...))
}

func TestDetachesFileEntriesEvenWithNoPatches(t *testing.T) {
	data := []loader.EntryOptions{{"id": "x", "name": "example", "config": map[string]any{"value": 1.0}}}
	var w warnings
	result := ApplyPatches(data, nil, w.warn).Data
	result[0]["disabled"] = true
	result[0]["config"].(map[string]any)["value"] = 2.0
	want := []loader.EntryOptions{{"id": "x", "name": "example", "config": map[string]any{"value": 1.0}}}
	if !reflect.DeepEqual(data, want) {
		t.Fatalf("input mutated: %#v", data)
	}
}

func TestClonesInsertedGroupsAndLetsLaterPatchesAddressTheirDescendants(t *testing.T) {
	insert := []any{map[string]any{"id": "g", "name": "group", "group": true,
		"config": []any{map[string]any{"id": "x", "name": "example", "config": map[string]any{"value": 1.0}}}}}
	var w warnings
	result := ApplyPatches(nil, []PatchOptions{{"insert": insert}, {"id": "x", "disabled": true}}, w.warn).Data
	children := result[0]["config"].([]any)
	child := children[0].(map[string]any)
	if child["disabled"] != true {
		t.Fatalf("child not patched: %#v", child)
	}
	child["config"].(map[string]any)["value"] = 2.0
	want := []any{map[string]any{"id": "x", "name": "example", "config": map[string]any{"value": 1.0}}}
	if !reflect.DeepEqual(insert[0].(map[string]any)["config"], want) {
		t.Fatalf("insert mutated: %#v", insert)
	}
	if len(w) != 0 {
		t.Fatalf("warnings: %v", w)
	}
}

func TestPatchReplacesTheWholeConfig(t *testing.T) {
	var w warnings
	result := ApplyPatches(nil, []PatchOptions{
		{"insert": []any{map[string]any{"id": "a", "name": "p", "config": map[string]any{"x": 1.0, "y": 2.0}}}},
		{"id": "a", "config": map[string]any{"y": 3.0}},
		{"id": "a", "disabled": true},
	}, w.warn).Data
	if !reflect.DeepEqual(result[0], loader.EntryOptions{"id": "a", "name": "p", "config": map[string]any{"y": 3.0}, "disabled": true}) {
		t.Fatalf("got %#v", result[0])
	}
}

func TestPatchDiagnostics(t *testing.T) {
	var w warnings
	result := ApplyPatches([]loader.EntryOptions{{"id": "a", "name": "p"}}, []PatchOptions{
		{"id": "missing", "disabled": true},
		{"disabled": true},
		{"id": "a", "name": "q", "disabled": true},
		{"id": "missing", "insert": []any{}},
		{"id": "a", "insert": []any{}},
	}, w.warn)
	want := []string{
		`patch: entry "missing" not found`,
		`patch: id is required for non-insert patches`,
		`patch: name mismatch for "a" (expected "p", got "q"), skipping`,
		`patch insert: entry "missing" not found`,
		`patch insert: entry "a" is not a group`,
	}
	if !reflect.DeepEqual([]string(w), want) {
		t.Fatalf("got %q", w)
	}
	if _, has := result.Data[0]["disabled"]; has {
		t.Fatal("skipped patch applied")
	}
}

func TestReplacedGroupConfigDropsOldChildren(t *testing.T) {
	var w warnings
	result := ApplyPatches(nil, []PatchOptions{
		{"insert": []any{map[string]any{"id": "g", "name": "cordis:group", "group": true,
			"config": []any{map[string]any{"id": "old", "name": "p"}}}}},
		{"id": "g", "config": []any{map[string]any{"name": "anon"}, map[string]any{"id": "new", "name": "p"}}},
		{"id": "old", "disabled": true},
		{"id": "new", "disabled": true},
	}, w.warn)
	if !reflect.DeepEqual([]string(w), []string{`patch: entry "old" not found`}) {
		t.Fatalf("warnings %q", w)
	}
	children := result.Data[0]["config"].([]any)
	if id, _ := children[0].(map[string]any)["id"].(string); len(id) != 8 {
		t.Fatalf("anonymous child id %q", id)
	}
	if children[1].(map[string]any)["disabled"] != true {
		t.Fatalf("new child not patched: %#v", children[1])
	}
	if owner := result.Index.Key("new", "disabled"); owner.Type != OwnerPatch || owner.Index != 3 {
		t.Fatalf("owner %#v", owner)
	}
	if owner := result.Index.Entry("new"); owner.Type != OwnerEmbedded || owner.Key != "config" || owner.Index != 1 {
		t.Fatalf("owner %#v", owner)
	}
}

func TestKeepsNonMappingInsertRowsForTheGroupToReject(t *testing.T) {
	// DSH keeps a row a patch inserts even when it is not an entry; the group
	// that mounts it rejects it with "entry must be an object" instead of
	// losing it silently.
	insert := []any{"plain", map[string]any{"id": "x", "name": "example"}}
	var w warnings
	result := ApplyPatches(nil, []PatchOptions{{"insert": insert}}, w.warn)
	if len(result.Rows) != 2 {
		t.Fatalf("rows %#v", result.Rows)
	}
	if len(result.Data) != 1 || result.Data[0].ID() != "x" {
		t.Fatalf("entries %#v", result.Data)
	}
	// a group config that a patch supplies keeps them too
	group := []any{map[string]any{"id": "g", "name": "group", "group": true,
		"config": []any{map[string]any{"id": "x", "name": "example"}}}}
	result = ApplyPatches(nil, []PatchOptions{{"insert": group}, {"id": "g", "insert": []any{"plain"}}}, w.warn)
	children := result.Rows[0].(map[string]any)["config"].([]any)
	if len(children) != 2 {
		t.Fatalf("group children %#v", children)
	}
	if len(w) != 0 {
		t.Fatalf("unexpected warnings %#v", w)
	}
}

func TestNonMappingInsertRowReachesTheMountedTree(t *testing.T) {
	app := yamlFixture(t, map[string]string{"root.yml": strings.Join([]string{
		"- id: g",
		"  name: cordis:group",
		"  group: true",
		"  config: []",
		"",
	}, "\n")})
	patch := loader.EntryOptions{"id": "g", "insert": []any{"plain"}}
	if err := app.loader.Update(app.entryID, loader.EntryOptions{"config": map[string]any{
		"path":    "./root.yml",
		"patches": []any{map[string]any(patch)},
	}}); err != nil {
		t.Fatal(err)
	}
	group, err := app.include.Tree().ResolveGroup("g")
	if err != nil {
		t.Fatal(err)
	}
	data := group.Data()
	if len(data) != 1 || data[0] != "plain" {
		t.Fatalf("mounted children %#v", data)
	}
	// the row never became an entry, so nothing registered it
	if _, ok := app.include.Tree().Store("plain"); ok {
		t.Fatal("a non-mapping row was registered as an entry")
	}
}
