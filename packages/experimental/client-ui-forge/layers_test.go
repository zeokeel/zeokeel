// Port of DSH packages/experimental/client-ui-forge/tests/layers.host.spec.ts and
// lens-version coverage from the changes views.

package clientuiforge

import "testing"

func TestLayersAttributesOverrideBuiltIns(t *testing.T) {
	attributes := "# comment\n*.md dsh-review-layer=test\nsrc/** -linguist-generated\n" +
		"generated/** linguist-generated\ndocs/*.txt dsh-review-layer=nonsense\n"
	attributesAt := AttributesOf(attributes)
	if got := attributesAt("README.md"); got.Layer == nil || *got.Layer != LayerTest {
		t.Fatalf("README.md = %+v", got)
	}
	if got := attributesAt("src/main.go"); got.Layer != nil || got.Generated {
		t.Fatalf("src/main.go = %+v", got)
	}
	if got := attributesAt("generated/x.go"); !got.Generated {
		t.Fatalf("generated/x.go = %+v", got)
	}
	if got := attributesAt("docs/a.txt"); got.Layer != nil {
		t.Fatalf("an unknown layer leaves the layer unspecified: %+v", got)
	}
	if got := attributesAt("docs/a.txt"); got.Generated {
		t.Fatalf("docs/a.txt = %+v", got)
	}
}

func TestLayersLaterLinesOverrideEarlier(t *testing.T) {
	attributesAt := AttributesOf("*.go dsh-review-layer=test\nsrc/*.go dsh-review-layer=interface\n")
	if got := attributesAt("src/a.go"); got.Layer == nil || *got.Layer != LayerInterface {
		t.Fatalf("src/a.go = %+v", got)
	}
	if got := attributesAt("other/a.go"); got.Layer == nil || *got.Layer != LayerTest {
		t.Fatalf("other/a.go = %+v", got)
	}
}

func TestLayersSkipsUnusablePatterns(t *testing.T) {
	attributesAt := AttributesOf("\"quoted\" dsh-review-layer=test\n!negated dsh-review-layer=test\n" +
		"[attr]macro dsh-review-layer=test\ndir/ dsh-review-layer=test\n")
	if got := attributesAt("quoted"); got.Layer != nil {
		t.Fatalf("quoted pattern applied: %+v", got)
	}
}

func TestFileLayersClassification(t *testing.T) {
	layers := NewFileLayers([]string{"custom/**"}, []string{"schemas/**"})
	files := []ParsedDiffFile{
		{Path: "src/main.go"},
		{Path: "src/main_test.go"},
		{Path: "custom/thing.js"},
		{Path: "schemas/a.json"},
		{Path: "package.json"},
		{Path: "README.md"},
		{Path: "docs/generated.md"},
	}
	classified := layers.Classify(files, "docs/generated.md linguist-generated\ndocs/*.md dsh-review-layer=implementation\n")
	want := []ForgeFileLayer{LayerImplementation, LayerTest, LayerTest, LayerInterface, LayerInterface,
		LayerImplementation, LayerImplementation}
	for index, file := range classified {
		if file.Layer != want[index] {
			t.Errorf("%s: layer = %q, want %q", file.Path, file.Layer, want[index])
		}
	}
}

func TestLensVersionMatchesDSH(t *testing.T) {
	cases := []struct {
		files []ForgeLensFile
		want  string
	}{
		{nil, "0bdcb81aee8d83"},
		{[]ForgeLensFile{{Path: "a.go", Digest: "deadbeef"}}, "11afe4ec29d891"},
		{[]ForgeLensFile{{Path: "a.go", Digest: "deadbeef"}, {Path: "dir/b.txt", Digest: "0123abcd"}}, "05e3b0f572a30e"},
	}
	for _, test := range cases {
		if got := LensVersion(test.files); got != test.want {
			t.Errorf("LensVersion(%v) = %q, want %q", test.files, got, test.want)
		}
	}
}
