package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func repoFiles() map[string]string {
	return map[string]string{
		"docs/spec/02-tech-baseline.md": specMD,
		"go.mod":                        goModText,
		"web/pnpm-lock.yaml":            lockText,
		"web/package.json":              `{"packageManager":"pnpm@12.28.0","engines":{"node":">=26.15.0"}}`,
		"deploy/Dockerfile":             "FROM node:26.15.0-trixie AS web\nFROM golang:1.27.5-trixie AS go\nFROM gcr.io/distroless/static-debian13:nonroot\n",
		".github/workflows/ci.yml":      ciYAML + "        with: { node-version: 26.15.0 }\n",
	}
}

func TestRunConsistentRepo(t *testing.T) {
	v, err := Run(writeRepo(t, repoFiles()))
	if err != nil {
		t.Fatal(err)
	}
	if len(v) != 0 {
		t.Fatalf("不应有违规：%v", v)
	}
}

func TestRunCollectsAllViolations(t *testing.T) {
	f := repoFiles()
	f["go.mod"] = strings.Replace(goModText, "pgx/v5 v5.13.0", "pgx/v5 v5.12.0", 1)
	f["deploy/Dockerfile"] = "FROM node:26.15.0 AS web\nFROM golang:1.27.5 AS go\nFROM alpine\n"
	f[".github/workflows/release.yml"] = "node-version: 24\n"
	v, err := Run(writeRepo(t, f))
	if err != nil {
		t.Fatal(err)
	}
	if len(v) != 3 {
		t.Fatalf("应有 3 处违规：%v", v)
	}
}

func TestRunMissingFile(t *testing.T) {
	f := repoFiles()
	delete(f, "go.mod")
	if _, err := Run(writeRepo(t, f)); err == nil {
		t.Fatal("缺少 go.mod 时应报错")
	}
}
