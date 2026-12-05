package packagemanifest

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestLocalizedTextRoundTripKeepsOrder(t *testing.T) {
	var text LocalizedText
	if err := json.Unmarshal([]byte(`{"zh":"筛选","en":"Filter","zh":"过滤"}`), &text); err != nil {
		t.Fatal(err)
	}
	if text.IsPlain() || !reflect.DeepEqual(text.Values(), []string{"过滤", "Filter"}) {
		t.Fatalf("values = %v", text.Values())
	}
	if en, ok := text.Get("en"); !ok || en != "Filter" {
		t.Fatalf("en = %q %v", en, ok)
	}
	out, _ := json.Marshal(text)
	if string(out) != `{"zh":"过滤","en":"Filter"}` {
		t.Fatalf("marshal = %s", out)
	}
	var plain LocalizedText
	if err := json.Unmarshal([]byte(`"Plain"`), &plain); err != nil || !plain.IsPlain() || plain.Text != "Plain" {
		t.Fatalf("plain = %#v %v", plain, err)
	}
	if err := json.Unmarshal([]byte(`3`), &plain); err == nil {
		t.Fatal("number accepted")
	}
	if got := Translations("en", "A", "zh", "甲").Values(); !reflect.DeepEqual(got, []string{"A", "甲"}) {
		t.Fatalf("translations = %v", got)
	}
}

func TestManifestDecodesDshBlock(t *testing.T) {
	var manifest DshPackageManifest
	raw := `{"name":"example-dsh-plugin","version":"1.0.0","engines":{"node":">=24","dsh":"0.1.5-alpha.1"},
	"dsh":{"manifestVersion":1,"bundle":{"patch":"./cordis.patch.yml"},"client":{"platform":"web"}}}`
	if err := json.Unmarshal([]byte(raw), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Engines["dsh"] != "0.1.5-alpha.1" || *manifest.Dsh.ManifestVersion != 1 || manifest.Dsh.Client.Platform != "web" {
		t.Fatalf("manifest = %#v", manifest)
	}
	patch := manifest.Dsh.Bundle.Patch
	if !patch.Single || !reflect.DeepEqual(patch.Paths, []string{"./cordis.patch.yml"}) {
		t.Fatalf("patch = %#v", patch)
	}
	out, _ := json.Marshal(manifest.Dsh.Bundle)
	if string(out) != `{"patch":"./cordis.patch.yml"}` {
		t.Fatalf("bundle = %s", out)
	}
	var list PatchPaths
	if err := json.Unmarshal([]byte(`["a.yml","b.yml"]`), &list); err != nil || list.Single || len(list.Paths) != 2 {
		t.Fatalf("list = %#v %v", list, err)
	}
}
