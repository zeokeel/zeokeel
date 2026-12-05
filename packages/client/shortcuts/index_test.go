// Port of DSH packages/client/shortcuts/tests/config.host.spec.ts.

package shortcuts

import (
	"encoding/json"
	"math"
	"reflect"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// dshConfigJSON is `Config.toJSON()` of the published
// @deepseek-ai/dsh-client-shortcuts@0.2.3-alpha.3 build (uids 12/13 → 0/1).
const dshConfigJSON = `{"uid":1,"refs":{"0":{"type":"number","meta":{"step":1,"min":1,"max":2147483646,"default":500,"volatile":true}},"1":{"type":"object","meta":{"default":{}},"dict":{"stopSequenceMs":0}}}}`

func TestConfigSchemaMatchesDSH(t *testing.T) {
	var got, want struct {
		Refs map[string]any `json:"refs"`
	}
	_ = json.Unmarshal(ConfigSchema.ToJSON(), &got)
	_ = json.Unmarshal([]byte(dshConfigJSON), &want)
	var gotNodes, wantNodes []any
	for _, node := range got.Refs {
		m := node.(map[string]any)
		delete(m, "dict")
		gotNodes = append(gotNodes, m)
	}
	for _, node := range want.Refs {
		m := node.(map[string]any)
		delete(m, "dict")
		wantNodes = append(wantNodes, m)
	}
	if len(gotNodes) != 2 || !(reflect.DeepEqual(gotNodes, wantNodes) || reflect.DeepEqual([]any{gotNodes[1], gotNodes[0]}, wantNodes)) {
		t.Fatalf("toJSON = %s", ConfigSchema.ToJSON())
	}
}

// registers no Host behavior
func TestRegistersNoHostBehavior(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(&Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
}

// validates positive sequence timing within the browser timer limit
func TestSequenceTimingBounds(t *testing.T) {
	parse := func(value any) (Config, error) {
		config := map[string]any{}
		if value != nil {
			config["stopSequenceMs"] = value
		}
		return schemastery.Parse[Config](ConfigSchema, config)
	}
	config, err := parse(nil)
	if err != nil || config.StopSequenceMs.Get() != float64(500) {
		t.Fatalf("default = %v, %v", config.StopSequenceMs, err)
	}
	config, err = parse(2_147_483_646)
	if err != nil || config.StopSequenceMs.Get() != float64(2_147_483_646) {
		t.Fatalf("max = %v, %v", config.StopSequenceMs, err)
	}
	for _, bad := range []any{0, -1, 1.5, 2_147_483_647, math.Inf(1), math.NaN()} {
		if _, err := parse(bad); err == nil {
			t.Fatalf("%v accepted", bad)
		}
	}
}
