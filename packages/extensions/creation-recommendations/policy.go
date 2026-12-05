// Go-only: the skill body and the placement references are embedded from the
// DSH npm package (`@deepseek-ai/dsh-creation-recommendations/skills` and
// `/references`), which a Go build cannot read from the package directory.

package creationrecommendations

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
)

//go:embed personalized_pages.md
var policyContent string

//go:embed references/*.md
var referenceFS embed.FS

// PolicyContent is the page-planning skill's Markdown body.
func PolicyContent() string { return policyContent }

// referenceFiles maps DSH's reference names to their embedded files.
var referenceFiles = map[string]string{
	"main-page":     "references/main-page.md",
	"session-tab":   "references/session-tab.md",
	"sidebar-entry": "references/sidebar-entry.md",
	"sidebar-right": "references/sidebar-right.md",
}

// ReferenceDirectory materializes the reference files once and returns the
// directory holding them, the Go answer to DSH's `import.meta.resolve` paths.
func ReferenceDirectory() (string, error) {
	root, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	data, err := referenceFS.ReadFile("references/main-page.md")
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	dir := filepath.Join(root, "zeokeel", "creation-recommendations", hex.EncodeToString(sum[:6]))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	for name, file := range referenceFiles {
		contents, err := referenceFS.ReadFile(file)
		if err != nil {
			return "", err
		}
		target := filepath.Join(dir, name+".md")
		if err := os.WriteFile(target, contents, 0o600); err != nil {
			return "", err
		}
	}
	return dir, nil
}

// ReferencePath is the materialized path of one placement reference.
func ReferencePath(name string) (string, error) {
	dir, err := ReferenceDirectory()
	if err != nil {
		return "", err
	}
	if _, ok := referenceFiles[name]; !ok {
		return "", fmt.Errorf("creation-recommendations: unknown reference %q", name)
	}
	return filepath.Join(dir, name+".md"), nil
}
