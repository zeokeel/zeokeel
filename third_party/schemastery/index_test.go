package schemastery

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/cosmokit"
)

// webConfig mirrors a typical DSH plugin `Config`.
var webConfig = Object(
	Field("host", String().Default("127.0.0.1").Description("bind address")),
	Field("port", Natural().Max(65535).Default(3080)),
	Field("apiKey", String().Role("secret").Volatile()),
	Field("trustedHosts", Array(String()).Default([]any{})),
)

type webOptions struct {
	Host         string             `json:"host"`
	Port         int                `json:"port"`
	APIKey       *cosmokit.Volatile `json:"apiKey"`
	TrustedHosts []string           `json:"trustedHosts"`
}

func TestParseDecodesDefaultsAndVolatile(t *testing.T) {
	options, err := Parse[webOptions](webConfig, map[string]any{"port": 8080.0, "apiKey": "k"})
	if err != nil {
		t.Fatal(err)
	}
	if options.Host != "127.0.0.1" || options.Port != 8080 || len(options.TrustedHosts) != 0 {
		t.Fatalf("decoded %+v", options)
	}
	if options.APIKey == nil || options.APIKey.Get() != "k" {
		t.Fatalf("volatile field not bound: %+v", options.APIKey)
	}
	next, _ := cosmokit.CreateVolatile("rotated")
	cosmokit.UpdateVolatile(options.APIKey, next)
	if options.APIKey.Get() != "rotated" {
		t.Fatal("reference is not stable")
	}
}

func TestValidateDoesNotMutateInputAndReportsPath(t *testing.T) {
	raw := map[string]any{"port": -1.0}
	_, err := webConfig.Validate(raw)
	var verr *ValidationError
	if !errors.As(err, &verr) || verr.Error() != "$.port expected number >= 0 but got -1" {
		t.Fatalf("got %v", err)
	}
	if len(raw) != 1 {
		t.Fatalf("input mutated: %v", raw)
	}
}

func TestCordisPluginConfigSchema(t *testing.T) {
	var _ cordis.ConfigSchema = webConfig
	merged := webConfig.Merge(map[string]any{"host": "a", "port": 1.0}, []cordis.Value{map[string]any{"port": 2.0}})
	if m := merged.(map[string]any); m["host"] != "a" || m["port"] != 2.0 {
		t.Fatalf("merge: %v", merged)
	}
}

func TestAutofixFallsBackToDefault(t *testing.T) {
	data := map[string]any{"port": "bad"}
	out, err := webConfig.Parse(data, Options{Autofix: true})
	if err != nil {
		t.Fatal(err)
	}
	if out.(map[string]any)["port"] != 3080 {
		t.Fatalf("got %v", out)
	}
	if _, ok := data["port"]; ok {
		t.Fatal("autofix keeps the invalid property")
	}
}

func TestTransformWritesAdaptedInput(t *testing.T) {
	upper := Transform(String(), func(v any, _ *Options) (any, error) { return strings.ToUpper(v.(string)), nil })
	data := map[string]any{"a": "x"}
	out, err := Object(Field("a", upper)).Parse(data)
	if err != nil || out.(map[string]any)["a"] != "X" || data["a"] != "X" {
		t.Fatalf("got %v %v %v", out, data, err)
	}
	failing := Transform(String(), func(_ any, o *Options) (any, error) { return nil, NewValidationError("bad", o) })
	if _, err := Object(Field("a", failing)).Parse(map[string]any{"a": "x"}); err == nil || err.Error() != "$.a bad" {
		t.Fatalf("got %v", err)
	}
}

func TestNestedVolatileRejected(t *testing.T) {
	schema := Object(Field("a", Object(Field("b", String().Volatile())).Volatile()))
	_, err := schema.Parse(map[string]any{})
	if err == nil || err.Error() != "$.a.b volatile fields require a fixed object path without an enclosing volatile field" {
		t.Fatalf("got %v", err)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("double volatile did not panic")
		}
	}()
	String().Volatile().Volatile()
}

func TestSimplify(t *testing.T) {
	got := webConfig.Simplify(map[string]any{"host": "127.0.0.1", "port": 8080.0, "trustedHosts": []any{}})
	m := got.(map[string]any)
	if len(m) != 1 || m["port"] != 8080.0 {
		t.Fatalf("got %v", got)
	}
}

func TestExtendCustomType(t *testing.T) {
	Extend("upper", func(data any, _ *Schema, options *Options, _ bool) (Result, error) {
		text, ok := data.(string)
		if !ok {
			return Result{}, NewValidationError("expected string but got "+fmt.Sprint(data), options)
		}
		return Result{Value: strings.ToUpper(text)}, nil
	})
	if out, err := newSchema("upper", "meta").Parse("a"); err != nil || out != "A" {
		t.Fatalf("got %v %v", out, err)
	}
	if _, err := newSchema("nope", "meta").Parse("a"); err == nil || err.Error() != `unsupported type "nope"` {
		t.Fatalf("got %v", err)
	}
}

func ExampleParse() {
	// DSH: z.object({ host: z.string().default('127.0.0.1'), port: z.natural().max(65535).default(3080) })
	config := Object(
		Field("host", String().Default("127.0.0.1")),
		Field("port", Natural().Max(65535).Default(3080)),
	)
	type options struct {
		Host string `json:"host"`
		Port int    `json:"port"`
	}
	parsed, err := Parse[options](config, map[string]any{"port": 8080.0})
	fmt.Println(parsed, err)
	_, err = Parse[options](config, map[string]any{"port": 70000.0})
	fmt.Println(err)
	// Output:
	// {127.0.0.1 8080} <nil>
	// $.port expected number <= 65535 but got 70000
}
