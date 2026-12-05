// Port of DSH packages/experimental/cua/src/bridge.ts (`connectCua`).
//
// The program-side object API is DSH's own published `lib/bridge.js`,
// embedded verbatim with the zod runtime it imports, and materialized on
// disk so a Node program can `import()` it by file URL.

package cua

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

// PackageVersion is the DSH release whose bridge is embedded.
const PackageVersion = "0.2.3-alpha.3"

//go:embed all:lib
var bridgeFiles embed.FS

var bridgeState struct {
	mu   sync.Mutex
	path string
}

// bridgeRoot is the materialization root (tests may override it).
var bridgeRoot = func() string {
	if dir, err := os.UserCacheDir(); err == nil && dir != "" {
		return filepath.Join(dir, "zeokeel", "dsh-cua")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".cache", "zeokeel", "dsh-cua")
	}
	return filepath.Join(os.TempDir(), "zeokeel-dsh-cua")
}

func bridgeDigest() (string, []string, error) {
	var names []string
	if err := fs.WalkDir(bridgeFiles, "lib", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			names = append(names, path)
		}
		return nil
	}); err != nil {
		return "", nil, err
	}
	sort.Strings(names)
	hash := sha256.New()
	for _, name := range names {
		data, _ := bridgeFiles.ReadFile(name)
		fmt.Fprintf(hash, "%s\x00%d\x00", name, len(data))
		hash.Write(data)
	}
	return hex.EncodeToString(hash.Sum(nil)[:6]), names, nil
}

// BridgePath materializes the embedded bridge and returns its file path.
func BridgePath() (string, error) {
	bridgeState.mu.Lock()
	defer bridgeState.mu.Unlock()
	if bridgeState.path != "" {
		if _, err := os.Stat(bridgeState.path); err == nil {
			return bridgeState.path, nil
		}
	}
	digest, names, err := bridgeDigest()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(bridgeRoot(), PackageVersion+"-"+digest)
	path := filepath.Join(dir, "bridge.js")
	marker := filepath.Join(dir, ".complete")
	if _, err := os.Stat(marker); err != nil {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", fmt.Errorf("CUA bridge could not be installed: %w", err)
		}
		if err := writeFileAtomically(filepath.Join(dir, "package.json"), []byte("{\"type\":\"module\"}\n")); err != nil {
			return "", fmt.Errorf("CUA bridge could not be installed: %w", err)
		}
		for _, name := range names {
			data, _ := bridgeFiles.ReadFile(name)
			target := filepath.Join(dir, filepath.FromSlash(name[len("lib/"):]))
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return "", fmt.Errorf("CUA bridge could not be installed: %w", err)
			}
			if err := writeFileAtomically(target, data); err != nil {
				return "", fmt.Errorf("CUA bridge could not be installed: %w", err)
			}
		}
		if err := writeFileAtomically(marker, nil); err != nil {
			return "", fmt.Errorf("CUA bridge could not be installed: %w", err)
		}
	}
	bridgeState.path = path
	return path, nil
}

// BridgeURL is the bridge's file URL (DSH `new URL('../lib/bridge.js',
// import.meta.url).href`).
func BridgeURL() (string, error) {
	path, err := BridgePath()
	if err != nil {
		return "", err
	}
	return fileURL(path), nil
}

func fileURL(path string) string {
	slashed := filepath.ToSlash(path)
	if len(slashed) > 0 && slashed[0] != '/' {
		slashed = "/" + slashed
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}

func writeFileAtomically(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".tmp-"+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	name := file.Name()
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(name)
		return err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	_ = os.Chmod(name, 0o644)
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}
