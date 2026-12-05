// Port of DSH packages/experimental/office-frame-forwarding-bundle/tests/composition.spec.ts
// and tests/metadata.spec.ts.
//
// The bundle's patch is data here, so the tests pin it, and the display
// metadata the plugin manager shows, against the published package (when the
// npm packages are installed).

package officeframeforwardingbundle

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"testing"
)

// published locates a file of the installed npm package.
func published(t *testing.T, rel string) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	path := filepath.Join(filepath.Dir(file), "..", "..", "..", "frontend", "node_modules", "@deepseek-ai",
		"dsh-office-frame-forwarding-bundle", filepath.FromSlash(rel))
	if _, err := os.Stat(path); err != nil {
		t.Skipf("published DSH packages are not installed at %s", path)
	}
	return path
}

// DSH: inserts frame forwarding as the shared consumer row without a config,
// then the Office preview.
func TestInsertsFrameForwardingAsTheSharedConsumerRowWithoutAConfigThenTheOfficePreview(t *testing.T) {
	want := []Row{
		{ID: "frame-forwarding", Name: "@deepseek-ai/dsh-frame-forwarding"},
		{ID: "office-preview", Name: "@deepseek-ai/dsh-client-ui-office-frame-forwarding"},
	}
	if !reflect.DeepEqual(Rows, want) {
		t.Fatal(Rows)
	}
	text, err := os.ReadFile(published(t, "cordis.patch.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if regexp.MustCompile(`(?m)^\s*config:`).Match(text) {
		t.Fatal("published rows carry a config")
	}
	matches := regexp.MustCompile(`(?m)-\s*id:\s*'?([A-Za-z0-9_@./-]+)'?\s*\n\s*name:\s*'([^']+)'`).FindAllStringSubmatch(string(text), -1)
	if len(matches) != len(Rows) {
		t.Fatalf("published patch has %d rows, Go table has %d", len(matches), len(Rows))
	}
	for index, match := range matches {
		if Rows[index].ID != match[1] || Rows[index].Name != match[2] {
			t.Fatalf("row %d = %+v, published %s/%s", index, Rows[index], match[1], match[2])
		}
	}
}

// DSH: presents the preinstalled Desktop experiment with its document artwork
// (the snapshot's titles and descriptions, and an SVG icon).
func TestPresentsThePreinstalledDesktopExperimentWithItsDocumentArtwork(t *testing.T) {
	want := map[string][2]string{
		"en": {"Office read-only preview", "Experimental native read-only Office preview. Disabled by default; renders only in Desktop."},
		"zh": {"Office 只读预览", "实验性原生 Office 只读预览。默认关闭，仅在 Desktop 中渲染。"},
		"ja": {"Office 読み取り専用プレビュー", "実験的なネイティブ Office 読み取り専用プレビューです。既定では無効で、Desktop でのみ描画します。"},
		"es": {"Vista previa de Office de solo lectura", "Vista previa nativa experimental de Office de solo lectura. Desactivada de forma predeterminada; solo se renderiza en Desktop."},
		"fr": {"Aperçu Office en lecture seule", "Aperçu Office natif expérimental en lecture seule. Désactivé par défaut ; le rendu n'a lieu que dans Desktop."},
		"de": {"Schreibgeschützte Office-Vorschau", "Experimentelle native schreibgeschützte Office-Vorschau. Standardmäßig deaktiviert; rendert nur in Desktop."},
		"ru": {"Предпросмотр Office только для чтения", "Экспериментальный нативный предпросмотр Office только для чтения. По умолчанию отключён; отрисовывается только в Desktop."},
		"pt": {"Visualização do Office somente leitura", "Visualização nativa experimental do Office somente leitura. Desativada por padrão; renderiza somente no Desktop."},
	}
	for locale, meta := range want {
		raw, err := os.ReadFile(published(t, "locale/"+locale+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var metadata struct {
			Meta struct {
				Title       string `json:"title"`
				Description string `json:"description"`
			} `json:"meta"`
		}
		if err := json.Unmarshal(raw, &metadata); err != nil {
			t.Fatal(locale, err)
		}
		if metadata.Meta.Title != meta[0] || metadata.Meta.Description != meta[1] {
			t.Fatalf("%s: %+v", locale, metadata.Meta)
		}
	}
	icon, err := os.ReadFile(published(t, "icon.svg"))
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^<svg width="36" height="36" viewBox="0 0 36 36"`).Match(icon) {
		t.Fatalf("icon: %.80s", icon)
	}
	var manifest struct {
		Icon string `json:"icon"`
		DSH  struct {
			Bundle struct {
				Patch string `json:"patch"`
			} `json:"bundle"`
		} `json:"dsh"`
	}
	raw, err := os.ReadFile(published(t, "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &manifest); err != nil || manifest.Icon != "./icon.svg" || manifest.DSH.Bundle.Patch != "./cordis.patch.yml" {
		t.Fatal(manifest, err)
	}
}
