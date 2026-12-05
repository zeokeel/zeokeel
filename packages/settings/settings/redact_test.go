// Port of DSH packages/settings/settings/tests/redact.spec.ts.

package settings

import (
	"reflect"
	"testing"

	z "github.com/zeokeel/zeokeel/third_party/schemastery"
)

var profileSchema = z.Object(
	z.Field("apiKey", z.String().Role("secret")),
	z.Field("apiKeyEnv", z.String().Role("credential-ref")),
	z.Field("baseURL", z.String()),
)

var adapterSchema = z.Object(
	z.Field("apiKey", z.String().Role("secret")),
	z.Field("providers", z.Dict(profileSchema)),
	z.Field("fallbacks", z.Array(profileSchema)),
	z.Field("nested", z.Object(z.Field("token", z.String().Role("secret")))),
)

func secret(set bool, path ...string) RedactedSecret { return RedactedSecret{Path: path, Set: set} }

func expectRedacted(t *testing.T, got RedactedValue, value any, secrets ...RedactedSecret) {
	t.Helper()
	if !reflect.DeepEqual(PlainConfig(got.Value), value) {
		t.Fatalf("value %#v", got.Value)
	}
	if secrets == nil {
		secrets = []RedactedSecret{}
	}
	if !reflect.DeepEqual(got.Secrets, secrets) {
		t.Fatalf("secrets %#v", got.Secrets)
	}
}

func TestRedactContainers(t *testing.T) {
	got := RedactSecrets(adapterSchema, map[string]any{
		"apiKey": "top-secret",
		"providers": map[string]any{
			"openai":    map[string]any{"apiKey": "sk-live", "apiKeyEnv": "OPENAI_API_KEY", "baseURL": "https://x"},
			"anthropic": map[string]any{"apiKeyEnv": "ANTHROPIC_API_KEY"},
		},
		"fallbacks": []any{map[string]any{"apiKey": "fb", "baseURL": "https://y"}},
		"nested":    map[string]any{},
	}, true)
	// Dict entries are visited in sorted key order (PARITY.md).
	expectRedacted(t, got, map[string]any{
		"providers": map[string]any{
			"openai":    map[string]any{"apiKeyEnv": "OPENAI_API_KEY", "baseURL": "https://x"},
			"anthropic": map[string]any{"apiKeyEnv": "ANTHROPIC_API_KEY"},
		},
		"fallbacks": []any{map[string]any{"baseURL": "https://y"}},
		"nested":    map[string]any{},
	},
		secret(true, "apiKey"),
		secret(false, "providers", "anthropic", "apiKey"),
		secret(true, "providers", "openai", "apiKey"),
		secret(true, "fallbacks", "0", "apiKey"),
		secret(false, "nested", "token"),
	)
}

func TestRedactUndefined(t *testing.T) {
	got := RedactSecrets(adapterSchema, nil, false)
	if got.Defined {
		t.Fatal("defined")
	}
	expectRedacted(t, got, nil, secret(false, "apiKey"), secret(false, "nested", "token"))
}

func TestRedactKeepsInputAndUndeclaredKeys(t *testing.T) {
	input := map[string]any{"apiKey": "frozen", "extra": map[string]any{"keep": true}}
	got := RedactSecrets(adapterSchema, input, true)
	if input["apiKey"] != "frozen" {
		t.Fatal("mutated")
	}
	expectRedacted(t, got, map[string]any{"extra": map[string]any{"keep": true}}, secret(true, "apiKey"), secret(false, "nested", "token"))
}

func TestRedactMalformedContainers(t *testing.T) {
	got := RedactSecrets(adapterSchema, map[string]any{"providers": "not-a-dict", "fallbacks": "not-an-array"}, true)
	expectRedacted(t, got, map[string]any{"providers": "not-a-dict", "fallbacks": "not-an-array"},
		secret(false, "apiKey"), secret(false, "nested", "token"))
}

func TestRedactSecretContainer(t *testing.T) {
	weird := z.Object(z.Field("blob", z.Object(z.Field("inner", z.String())).Role("secret")))
	expectRedacted(t, RedactSecrets(weird, map[string]any{"blob": map[string]any{"inner": "x"}}, true), map[string]any{}, secret(true, "blob"))
}

func TestRedactSecretDictEntries(t *testing.T) {
	tokens := z.Object(z.Field("tokens", z.Dict(z.String().Role("secret"))))
	expectRedacted(t, RedactSecrets(tokens, map[string]any{"tokens": map[string]any{"a": "x", "b": "y"}}, true),
		map[string]any{"tokens": map[string]any{}}, secret(true, "tokens", "a"), secret(true, "tokens", "b"))
}

func TestRedactBareNodes(t *testing.T) {
	expectRedacted(t, RedactSecrets(&z.Schema{Type: "dict"}, map[string]any{"k": "v"}, true), map[string]any{"k": "v"})
	expectRedacted(t, RedactSecrets(&z.Schema{Type: "object"}, map[string]any{"k": "v"}, true), map[string]any{"k": "v"})
	expectRedacted(t, RedactSecrets(&z.Schema{Type: "array"}, []any{"v"}, true), []any{"v"})
	expectRedacted(t, RedactSecrets(&z.Schema{Type: "union"}, "visible", true), "visible")
}

func TestRedactUnionIntersectTransform(t *testing.T) {
	token := func(secretRole bool) *z.Schema {
		s := z.String()
		if secretRole {
			s = s.Role("secret")
		}
		return z.Object(z.Field("token", s))
	}
	schema := z.Object(
		z.Field("union", z.Union(token(true), token(false))),
		z.Field("intersection", z.Intersect(token(true), z.Object(z.Field("name", z.String())))),
		z.Field("transformed", z.Transform(token(true), func(v any, _ *z.Options) (any, error) { return v, nil })),
	)
	got := RedactSecrets(schema, map[string]any{
		"union": map[string]any{"token": "union-secret"}, "intersection": map[string]any{"token": "intersection-secret", "name": "visible"},
		"transformed": map[string]any{"token": "transformed-secret"},
	}, true)
	expectRedacted(t, got, map[string]any{"union": map[string]any{}, "intersection": map[string]any{"name": "visible"}, "transformed": map[string]any{}},
		secret(true, "union", "token"), secret(true, "intersection", "token"), secret(true, "transformed", "token"))
}
