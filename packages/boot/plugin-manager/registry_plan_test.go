// Port of DSH packages/boot/plugin-manager/tests/registry.spec.ts
// (`registryPlan` cases; `normalizeRegistry` is covered by
// refusal_shapes_test.go's registry answers).

package pluginmanager

import (
	"reflect"
	"testing"
)

const (
	testMirror = "https://registry.npmmirror.com/"
	testCorp   = "https://npm.corp.example/"
)

func planStrings(plan []*string) []any {
	out := make([]any, len(plan))
	for index, registry := range plan {
		if registry == nil {
			out[index] = nil
			continue
		}
		out[index] = *registry
	}
	return out
}

func TestRegistryPlan(t *testing.T) {
	official := OfficialNPMRegistry
	// The shipped configuration on a machine whose pnpm names npm's own registry.
	shipped := PluginRegistries{Registry: nil, FallbackRegistries: []string{testMirror}, Resolved: &official}
	cases := []struct {
		name       string
		requested  *string
		configured PluginRegistries
		want       []any
	}{
		{"pnpm's own public registry first, then the fallbacks", nil, shipped, []any{nil, testMirror}},
		{"a requested registry moves to the front when configured", strPtr(testMirror), shipped, []any{testMirror, nil}},
		{"a private registry is asked alone", strPtr(testCorp), shipped, []any{testCorp}},
		{"a configured private registry leads its fallbacks",
			nil, PluginRegistries{Registry: strPtr(testCorp), Resolved: &official}, []any{testCorp}},
		{"a configured private registry keeps its fallback",
			nil, PluginRegistries{Registry: strPtr(testCorp), FallbackRegistries: []string{testMirror}, Resolved: &official},
			[]any{testCorp, testMirror}},
		{"a private pnpm default is asked alone", nil,
			PluginRegistries{Registry: nil, FallbackRegistries: []string{testMirror}, Resolved: strPtr(testCorp)}, []any{nil}},
		{"a public mirror over a private default is asked alone",
			strPtr(testMirror), PluginRegistries{Registry: nil, FallbackRegistries: []string{testMirror}, Resolved: strPtr(testCorp)},
			[]any{testMirror}},
		{"an unknown pnpm default is asked alone",
			nil, PluginRegistries{Registry: nil, FallbackRegistries: []string{testMirror}}, []any{nil}},
		{"a requested registry outside an unknown default is asked alone",
			strPtr(testMirror), PluginRegistries{Registry: nil, FallbackRegistries: []string{testMirror}}, []any{testMirror}},
		{"a registry pnpm already names is asked once",
			nil, PluginRegistries{Registry: nil, FallbackRegistries: []string{testMirror, testCorp}, Resolved: strPtr(testMirror)},
			[]any{nil, testCorp}},
		{"each registry is listed once",
			nil, PluginRegistries{Registry: strPtr(testMirror), FallbackRegistries: []string{testMirror, testCorp}, Resolved: &official},
			[]any{testMirror, testCorp}},
	}
	for _, c := range cases {
		if got := planStrings(RegistryPlan(c.requested, c.configured)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
