// Go-only end-to-end test of the deployment Kit transport against the real
// published Kit CLI (`@deepseek-ai/libreoffice-kit`, `lib/cli.js`): a generated
// OOXML document is converted and rendered by the actual engine through
// kitcli.go, so the success path is exercised for real rather than scripted.
//
// Skipped when this Host has no Kit installation; fails under
// ZEOKEEL_REQUIRE_INTEROP, like the other environment-dependent Office tests.

package officekit

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// realKitDirectory locates the published Kit in the repository's frontend
// installation, or the deployment's own knob, and reports whether this Host
// can run it.
func realKitDirectory(t *testing.T) string {
	t.Helper()
	candidates := []string{}
	if configured := strings.TrimSpace(os.Getenv(KitCLIEnvironment)); configured != "" {
		candidates = append(candidates, configured)
	}
	candidates = append(candidates, filepath.Join("..", "..", "..", "frontend", "node_modules", "@deepseek-ai", "libreoffice-kit"))
	for _, candidate := range candidates {
		absolute, err := filepath.Abs(candidate)
		if err != nil {
			continue
		}
		if info, err := os.Stat(absolute); err != nil || !info.IsDir() {
			continue
		}
		if _, err := ParseKitCLI(absolute); err != nil {
			continue
		}
		return absolute
	}
	if os.Getenv("ZEOKEEL_REQUIRE_INTEROP") != "" {
		t.Fatal("no LibreOffice Kit installation for the real Kit CLI test")
	}
	t.Skip("environment: no LibreOffice Kit installation on this Host")
	return ""
}

// minimalDocx is a one-paragraph WordprocessingML document.
func minimalDocx(t *testing.T) []byte {
	t.Helper()
	return docxWithBody(t, `<w:p><w:r><w:t>Office Kit</w:t></w:r></w:p>`)
}

// fontDeclaredDocx is a one-paragraph document whose run declares `font` as its
// only typeface, so the Kit's OOXML font-table inspection has a name to look up
// in this Host's installed fonts.
func fontDeclaredDocx(t *testing.T, font string) []byte {
	t.Helper()
	return docxWithBody(t, `<w:p><w:r><w:rPr><w:rFonts w:ascii="`+font+`" w:hAnsi="`+font+`"/></w:rPr>`+
		`<w:t>Office Kit</w:t></w:r></w:p>`)
}

// docxWithBody packs `body` into a minimal but valid WordprocessingML package.
func docxWithBody(t *testing.T, body string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	parts := map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`,
		"_rels/.rels": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"word/document.xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` + body + `</w:body></w:document>`,
	}
	for name, content := range parts {
		entry, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

// TestRealKitCLIConvertsDiscoversAndRenders drives the published Kit CLI
// through the provider: discovery metadata, a real PDF conversion, and a real
// PNG rendering.
func TestRealKitCLIConvertsDiscoversAndRenders(t *testing.T) {
	if testing.Short() {
		t.Skip("environment: the real Kit CLI starts a LibreOffice engine")
	}
	t.Setenv(KitCLIEnvironment, realKitDirectory(t))
	f := mountProvider(t, nil, nil, nil)

	info, err := f.kit.DiscoverRuntime()
	if err != nil || info == nil || info["backend"] == nil {
		t.Fatalf("%+v %v", info, err)
	}
	if encoded, err := json.Marshal(info); err != nil || len(encoded) == 0 {
		t.Fatalf("%s %v", encoded, err)
	}

	document := minimalDocx(t)
	request := OfficeKitRequest{Extension: "docx", Priority: PriorityForeground, Source: OfficeKitSource{
		Key: "real", Version: "v1", Bytes: func() *int64 { size := int64(len(document)); return &size }(),
		Read: func(context.Context, int64) (SourceRead, error) {
			return SourceRead{Bytes: document, Version: "v1"}, nil
		}}}
	converted, err := f.kit.Convert(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(converted.PDF, []byte("%PDF-")) || len(converted.PDF) < 1024 {
		t.Fatalf("pdf = %d bytes, %q", len(converted.PDF), converted.PDF[:min(8, len(converted.PDF))])
	}
	if !strings.HasSuffix(strings.TrimSpace(string(converted.PDF)), "%%EOF") {
		t.Fatal("the PDF is incomplete")
	}

	images, err := f.kit.RenderImages(context.Background(), OfficeImagesRequest{Extension: "docx", Renderer: RendererLibreOffice,
		Source: request.Source, DPI: 72, MaxImages: 10, MaxPixels: 1 << 24, MaxDimension: 2000, MaxBytes: 1 << 24})
	if err != nil {
		t.Fatal(err)
	}
	if images.Renderer != RendererLibreOffice || images.PageCount != 1 || len(images.Images) != 1 {
		t.Fatalf("%+v", images)
	}
	image := images.Images[0]
	if image.Page != 1 || image.Width < 100 || image.Height < 100 || !bytes.HasPrefix(image.PNG, pngSignature) {
		t.Fatalf("%+v (%d bytes)", image, len(image.PNG))
	}
	if images.DPI != 72 {
		t.Fatalf("dpi = %d", images.DPI)
	}
}

// TestRealKitCLIMapsARealEngineFailure: the engine's own classification and
// message reach the provider unchanged.
func TestRealKitCLIMapsARealEngineFailure(t *testing.T) {
	if testing.Short() {
		t.Skip("environment: the real Kit CLI starts a LibreOffice engine")
	}
	t.Setenv(KitCLIEnvironment, realKitDirectory(t))
	f := mountProvider(t, nil, nil, nil)
	garbage := []byte("not an OOXML package")
	_, err := f.kit.Convert(context.Background(), OfficeKitRequest{Extension: "docx", Priority: PriorityForeground,
		Source: OfficeKitSource{Key: "garbage", Version: "v1",
			Read: func(context.Context, int64) (SourceRead, error) {
				return SourceRead{Bytes: garbage, Version: "v1"}, nil
			}}})
	if codeOf(err) != CodeInvalidDocument {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), "Input is not a supported, bounded OOXML archive.") {
		t.Fatalf("message = %q", err)
	}
}

// TestRealKitCLIEnforcesTheEngineLimits: the three capacity categories that
// only the engine can trigger are the Kit's own and cross the transport
// unchanged. DSH's capacity cases (`outputs.spec.ts` / `provider.spec.ts`) pin
// the same categories; a scripted Kit cannot reach them because the limit lives
// inside the engine (`input-too-large` at archive intake, `output-too-large` on
// the written PDF, `timeout` on the engine deadline).
func TestRealKitCLIEnforcesTheEngineLimits(t *testing.T) {
	if testing.Short() {
		t.Skip("environment: the real Kit CLI starts a LibreOffice engine")
	}
	directory := realKitDirectory(t)
	t.Setenv(KitCLIEnvironment, directory)
	kit, err := ParseKitCLI(directory)
	if err != nil {
		t.Fatal(err)
	}
	document := minimalDocx(t)
	source := filepath.Join(t.TempDir(), "source.docx")
	if err := os.WriteFile(source, document, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name    string
		options ConverterOptions
		want    string
	}{
		// One byte under the package, so the engine's intake rejects it.
		{"input bytes", ConverterOptions{MaxInputBytes: int64(len(document)) - 1}, "input-too-large"},
		// Any PDF this document produces is larger than this.
		{"output bytes", ConverterOptions{MaxOutputBytes: 128}, "output-too-large"},
		// A deadline no engine start can meet.
		{"deadline", ConverterOptions{TimeoutMs: 1}, "timeout"},
	} {
		t.Run(c.name, func(t *testing.T) {
			converter, err := kit.CreateConverter(c.options)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = converter.Dispose() }()
			output := filepath.Join(t.TempDir(), "converted.pdf")
			if _, err := converter.Render(context.Background(), source, output); err == nil {
				t.Fatal("the engine accepted an operation past its limit")
			} else {
				var conversion *KitConversionError
				if !errors.As(err, &conversion) {
					t.Fatalf("err = %v", err)
				}
				if got := conversion.ErrorCode(); got != c.want {
					t.Fatalf("code = %q (%q), want %q", got, conversion.Error(), c.want)
				}
			}
			if _, err := os.Stat(output); err == nil {
				t.Fatal("the engine left an output file behind")
			}
		})
	}
}

// TestRealKitCLIReportsMissingFonts: the missing-font report comes from the
// Kit's own OOXML font-table inspection against this Host's installed fonts,
// and the provider passes the names through unchanged (DSH's `missingFonts`
// capacity case, which needs a real engine and a real font set).
func TestRealKitCLIReportsMissingFonts(t *testing.T) {
	if testing.Short() {
		t.Skip("environment: the real Kit CLI starts a LibreOffice engine")
	}
	t.Setenv(KitCLIEnvironment, realKitDirectory(t))
	f := mountProvider(t, nil, nil, nil)
	const font = "Zeokeel Missing Font QX"
	document := fontDeclaredDocx(t, font)
	size := int64(len(document))
	converted, err := f.kit.Convert(context.Background(), OfficeKitRequest{Extension: "docx", Priority: PriorityForeground,
		Source: OfficeKitSource{Key: "missing-font", Version: "v1", Bytes: &size,
			Read: func(context.Context, int64) (SourceRead, error) {
				return SourceRead{Bytes: document, Version: "v1"}, nil
			}}})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(converted.PDF, []byte("%PDF-")) {
		t.Fatalf("pdf = %d bytes", len(converted.PDF))
	}
	if len(converted.MissingFonts) != 1 || converted.MissingFonts[0] != font {
		t.Fatalf("missingFonts = %q, want [%q]", converted.MissingFonts, font)
	}
}

// TestRealKitCLIConvertsConcurrently: two operations admitted at once run as
// independent Kit children, so parallel previews of different documents each
// receive their own complete result (the conversion queue allows
// `maxConcurrentConversions` at a time, and the deployment transport starts one
// child per operation).
func TestRealKitCLIConvertsConcurrently(t *testing.T) {
	if testing.Short() {
		t.Skip("environment: the real Kit CLI starts a LibreOffice engine")
	}
	t.Setenv(KitCLIEnvironment, realKitDirectory(t))
	f := mountProvider(t, nil, nil, map[string]any{"maxConcurrentConversions": 2})
	requests := map[string][]byte{
		"first":  docxWithBody(t, `<w:p><w:r><w:t>first document</w:t></w:r></w:p>`),
		"second": docxWithBody(t, `<w:p><w:r><w:t>second document, a different length</w:t></w:r></w:p>`),
	}
	type outcome struct {
		pdf []byte
		err error
	}
	results := make(chan outcome, len(requests))
	for key, document := range requests {
		go func(key string, document []byte) {
			size := int64(len(document))
			converted, err := f.kit.Convert(context.Background(), OfficeKitRequest{Extension: "docx", Priority: PriorityForeground,
				Source: OfficeKitSource{Key: OfficeSourceKey(key), Version: "v1", Bytes: &size,
					Read: func(context.Context, int64) (SourceRead, error) {
						return SourceRead{Bytes: document, Version: "v1"}, nil
					}}})
			results <- outcome{converted.PDF, err}
		}(key, document)
	}
	pdfs := make([][]byte, 0, len(requests))
	for range requests {
		result := <-results
		if result.err != nil {
			t.Fatal(result.err)
		}
		if !bytes.HasPrefix(result.pdf, []byte("%PDF-")) || !bytes.HasSuffix(bytes.TrimSpace(result.pdf), []byte("%%EOF")) {
			t.Fatalf("incomplete pdf: %d bytes", len(result.pdf))
		}
		pdfs = append(pdfs, result.pdf)
	}
	if bytes.Equal(pdfs[0], pdfs[1]) {
		t.Fatal("both conversions returned the same document")
	}
}
