// Go-only: the published package files a `!!js` expression locates.
//
// The shipped presets give skill-filesystem the dsh-doc skill directory as
// `path.join(path.dirname(createRequire(baseUrl).resolve(
// '@deepseek-ai/dsh-agent-preset/package.json')), 'skills')`. skills/,
// package.json and LICENSE are byte-identical to
// @deepseek-ai/dsh-agent-preset@0.2.3-alpha.3 from npm (skills_test.go pins
// them against frontend/node_modules when that is installed).
//
// They are embedded and materialized, once per version and content hash, into
//
//	os.UserCacheDir()/zeokeel/agent-preset/<version>-<sha12>/
//
// with the directory tree created 0700 and owned by the current user. An
// existing copy is reused only when the directory is private to this user and
// every embedded file still verifies byte for byte; anything else is an error.
// There is deliberately no fallback to a shared, world-writable location such
// as /tmp: another local user could plant files there (audit #14).

package agentpreset

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"sync"

	"github.com/zeokeel/zeokeel/packages/util/fsmode"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// PackageVersion is the published DSH version whose files are embedded.
const PackageVersion = "0.2.3-alpha.3"

//go:embed package.json LICENSE skills
var packageFiles embed.FS

// PackageFiles returns the embedded published files (package.json, LICENSE,
// skills/...).
func PackageFiles() fs.FS { return packageFiles }

func init() {
	loader.RegisterPackageRoot(PackageName, PackageRoot)
}

// userCacheDir is os.UserCacheDir behind a seam: a test points
// XDG_CACHE_HOME at a temporary directory and calls it through PackageRoot.
var userCacheDir = os.UserCacheDir

var packageState struct {
	mu   sync.Mutex
	root string
}

// embeddedFiles lists the embedded file paths in a stable order.
func embeddedFiles() ([]string, error) {
	var files []string
	err := fs.WalkDir(packageFiles, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			files = append(files, name)
		}
		return nil
	})
	sort.Strings(files)
	return files, err
}

// contentHash hashes every embedded path and its bytes.
func contentHash(files []string) (string, error) {
	sum := sha256.New()
	for _, name := range files {
		data, err := packageFiles.ReadFile(name)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(sum, "%s\x00%d\x00", name, len(data))
		sum.Write(data)
	}
	return hex.EncodeToString(sum.Sum(nil))[:12], nil
}

// packageDirName is the content-addressed directory name
// `<version>-<sha12>`: a new embedded revision can never reuse an older
// directory.
func packageDirName() (string, error) {
	files, err := embeddedFiles()
	if err != nil {
		return "", err
	}
	hash, err := contentHash(files)
	if err != nil {
		return "", err
	}
	return PackageVersion + "-" + hash, nil
}

// PackageRoot materializes the embedded package files and returns the
// directory standing in for node_modules/@deepseek-ai/dsh-agent-preset.
func PackageRoot() (string, error) {
	packageState.mu.Lock()
	defer packageState.mu.Unlock()
	if packageState.root != "" {
		return packageState.root, nil
	}
	name, err := packageDirName()
	if err != nil {
		return "", installError(err)
	}
	base, err := userCacheDir()
	if err != nil || base == "" {
		if err == nil {
			err = errors.New("no per-user cache directory is configured")
		}
		return "", installError(err)
	}
	root := filepath.Join(base, "zeokeel", "agent-preset", name)
	if err := installPackage(root); err != nil {
		return "", err
	}
	packageState.root = root
	return root, nil
}

// SkillsDir returns the materialized `skills` directory.
func SkillsDir() (string, error) {
	root, err := PackageRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "skills"), nil
}

// installPackage writes the embedded files under root, reusing the files that
// already match, then verifies the whole set. root must be a directory private
// to the current user: a copy another local user could write to is refused
// rather than trusted.
func installPackage(root string) error {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return installError(err)
	}
	// On Windows the mode does not describe access; checkPrivateDir reads the
	// ACL instead, and repairs one an earlier run left too broad (see
	// private_windows.go). On POSIX it is the same mode check as before.
	if err := checkPrivateDir(root); err != nil {
		return installError(err)
	}
	files, err := embeddedFiles()
	if err != nil {
		return installError(err)
	}
	for _, name := range files {
		data, err := packageFiles.ReadFile(name)
		if err != nil {
			return installError(err)
		}
		target := filepath.Join(root, filepath.FromSlash(name))
		if current, err := os.ReadFile(target); err == nil && bytes.Equal(current, data) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return installError(err)
		}
		if err := writeAtomically(target, data); err != nil {
			return installError(err)
		}
	}
	// Verify what is on disk, not what was written: the directory may have
	// been materialized by an earlier run, and a file this process wrote can
	// still be unreadable afterwards.
	for _, name := range files {
		data, err := packageFiles.ReadFile(name)
		if err != nil {
			return installError(err)
		}
		current, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			return installError(err)
		}
		if !bytes.Equal(current, data) {
			return installError(fmt.Errorf("%s does not match the embedded package", name))
		}
	}
	return nil
}

func installError(err error) error {
	return fmt.Errorf("agent-preset package files could not be installed: %w", err)
}

func writeAtomically(target string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(target), ".tmp-"+path.Base(filepath.ToSlash(target))+"-*")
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
	// A POSIX-mode call: the file is already complete, and on Windows this only
	// clears the read-only attribute, so its outcome must not discard the write.
	if err := fsmode.Restrict(name, 0o644); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, target); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}
