// Port of DSH packages/document/office-kit/tests/kit-lookup.spec.ts,
// engine-resolver.spec.ts and engine-package.spec.ts (selected cases).

package officekit

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReportsAMissingKitModuleWithTheLookupFailure(t *testing.T) {
	failure := errors.New("Cannot find package")
	resolution := ResolveKitModule(func() (string, error) { return "", failure })
	if resolution.Kind != "missing" || resolution.Error != failure {
		t.Fatal(resolution)
	}
}

func TestResolvesEnginesFromTheConsumerKitInstallation(t *testing.T) {
	root := t.TempDir()
	entry := filepath.Join(root, "app.asar", "node_modules", "@deepseek-ai", "libreoffice-kit", "lib", "index.js")
	write := func(name string) {
		dir := filepath.Join(root, "app.asar", "node_modules", filepath.FromSlash(name))
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, "package.json"), []byte("{}"), 0o644)
	}
	write("@deepseek-ai/libreoffice-kit-linux-x64-glibc")
	write("@deepseek-ai/libreoffice-kit-wasm")
	resolution := ResolveKitModule(func() (string, error) { return entry, nil })
	native, err := resolution.ResolveEnginePackage("@deepseek-ai/libreoffice-kit-linux-x64-glibc")
	if err != nil || !strings.Contains(native, "app.asar.unpacked") {
		t.Fatal(native, err)
	}
	wasm, err := resolution.ResolveEnginePackage("@deepseek-ai/libreoffice-kit-wasm")
	if err != nil || strings.Contains(wasm, "unpacked") {
		t.Fatal(wasm, err)
	}
	if _, err := resolution.ResolveEnginePackage("@deepseek-ai/absent"); !errors.Is(err, ErrModuleNotFound) {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Join(root, "app.asar", "node_modules", "@deepseek-ai", "broken"), 0o755)
	if _, err := resolution.ResolveEnginePackage("@deepseek-ai/broken"); err == nil || !strings.Contains(err.Error(), "Installed LibreOfficeKit package is incomplete: @deepseek-ai/broken. Reinstall the package.") {
		t.Fatal(err)
	}
	if got := unpackedPath(`C:\a.asar\b`); got != `C:\a.asar.unpacked\b` {
		t.Fatal(got)
	}
}
