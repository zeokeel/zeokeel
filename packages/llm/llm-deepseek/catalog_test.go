// Port of DSH packages/llm/llm-deepseek/tests/{image-tokens.spec.ts,
// model-info.spec.ts, built-in-catalog.spec.ts}.

package llmdeepseek

import (
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	packagemanifest "github.com/zeokeel/zeokeel/packages/util/package-manifest"
)

func TestDeepSeekImageTokens(t *testing.T) {
	for _, c := range [][3]int{
		{100, 100, 184}, {544, 544, 184}, {640, 480, 206}, {800, 800, 422}, {1024, 768, 496}, {1066, 600, 407},
		{1300, 1300, 994}, {1920, 1080, 968}, {2000, 2000, 994}, {5000, 5000, 994}, {300, 50, 200}, {8192, 100, 593}, {16, 8192, 590},
		{9000, 1, 1024}, {1, 9000, 1024}, {12, 1123, 380}, {89, 2076, 254},
	} {
		if got := DeepSeekImageTokens(c[0], c[1]); got != c[2] {
			t.Fatalf("%dx%d: got %d want %d", c[0], c[1], got, c[2])
		}
	}
	for _, c := range [][2]int{{2000, 2000}, {5000, 5000}, {8192, 8192}, {16, 8192}, {9000, 1}, {1, 9000}} {
		if DeepSeekImageTokens(c[0], c[1]) > 1024 {
			t.Fatal(c)
		}
	}
}

func TestDeepSeekRequestImageDimensions(t *testing.T) {
	sent := DeepSeekRequestImageDimensions(1224, 1429)
	if sent.Width != 1187 || sent.Height != 1386 || DeepSeekImageTokens(1224, 1429) != 959 || DeepSeekImageTokens(sent.Width, sent.Height) != 992 {
		t.Fatalf("%+v", sent)
	}
	for _, c := range [][4]int{{800, 800, 800, 800}, {1302, 1302, 1302, 1302}, {8192, 78, 8192, 78}, {1, 9000, 1, 9000},
		{1303, 1303, 1302, 1302}, {2048, 2048, 1302, 1302}, {2048, 1024, 1848, 924}, {3840, 2160, 1708, 961}, {1080, 2400, 838, 1862}} {
		sent := DeepSeekRequestImageDimensions(c[0], c[1])
		if sent.Width != c[2] || sent.Height != c[3] {
			t.Fatalf("%v: %+v", c, sent)
		}
		if DeepSeekImageTokens(sent.Width, sent.Height) != DeepSeekImageTokens(c[0], c[1]) {
			t.Fatal(c)
		}
	}
}

func TestCatalogModelInfo(t *testing.T) {
	got := CatalogModelInfo("deepseek-official", DeepSeekCatalogModel{ID: "embedded-model"}, nil)
	want := llm.LlmModelInfo{Provider: "deepseek-official", ID: "embedded-model", Name: "embedded-model", InputModalities: []llm.ModelModality{llm.ModalityText}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	badge := llm.LlmModelBadge{Text: packagemanifest.LocalizedText{Text: "1017"}, Tone: "info"}
	got = CatalogModelInfo("deepseek-official", DeepSeekCatalogModel{ID: "deepseek-flash", Name: ptr("DeepSeek-V4.1-Flash")}, &badge)
	if got.Name != "DeepSeek-V4.1-Flash" || got.Badge == nil || !reflect.DeepEqual(*got.Badge, badge) {
		t.Fatalf("%+v", got)
	}
}

func resolvedModels(t *testing.T, options Options) []DeepSeekCatalogModel {
	t.Helper()
	resolved, err := ResolveAdapterOptions(options, nil)
	if err != nil {
		t.Fatal(err)
	}
	return resolved.Models
}

func TestBuiltInCatalog(t *testing.T) {
	validated, err := Config.Validate(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	for _, models := range [][]DeepSeekCatalogModel{
		resolvedModels(t, Options{}),
		resolvedModels(t, Options{"models": DefaultModels()}),
		resolvedModels(t, PlainOptions(validated.(map[string]any))),
	} {
		if !IsBuiltInCatalog(models) {
			t.Fatalf("%+v", models)
		}
	}
	models := resolvedModels(t, Options{})
	flash, pro := models[0], models[1]
	widened := flash.Clone()
	widened.ContextWindow = ptr(524_288.0)
	for _, custom := range [][]DeepSeekCatalogModel{{flash}, {widened, pro}, {pro, flash}, {}} {
		if IsBuiltInCatalog(custom) {
			t.Fatalf("%+v", custom)
		}
	}
}
