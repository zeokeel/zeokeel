// Port of DSH packages/spill/spill-local/src/store.ts.
//
// Cordis-free storage mechanics for the local spill backend: private
// session-scoped directory selection, safe-name derivation, path-traversal
// protection, and the exclusive owner-only write.

package spilllocal

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf16"
)

// DefaultRootPrefix is shared by default-root creation and startup discovery.
const DefaultRootPrefix = "dsh-spill-"

var (
	defaultRootOnce sync.Once
	defaultRoot     string
	defaultRootErr  error
)

// PrivateRoot returns the lazily-created private (0700) per-process spill
// root under the OS temp dir.
func PrivateRoot() (string, error) {
	defaultRootOnce.Do(func() { defaultRoot, defaultRootErr = mkdtemp(os.TempDir(), DefaultRootPrefix) })
	return defaultRoot, defaultRootErr
}

const mkdtempChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// mkdtemp is Node fs.mkdtempSync: prefix plus six random alphanumerics, mode
// 0700 (Go's os.MkdirTemp appends a different suffix shape, which DSH's
// discovery would not match).
func mkdtemp(base, prefix string) (string, error) {
	for attempt := 0; attempt < 100; attempt++ {
		var raw [6]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return "", err
		}
		suffix := make([]byte, 6)
		for i, b := range raw {
			suffix[i] = mkdtempChars[int(b)%len(mkdtempChars)]
		}
		path := filepath.Join(base, prefix+string(suffix))
		err := os.Mkdir(path, 0o700)
		if err == nil {
			return path, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("mkdtemp: no free name under %s", base)
}

// EncodeSegment encodes an arbitrary string as one safe path segment,
// injectively over all UTF-16 strings: each code unit is kept literal
// (`[A-Za-z0-9._-]`) or escaped as `~XXXX`; `~` is itself escaped; `.`/`..`
// are escaped whole; the empty string encodes to `~`.
func EncodeSegment(raw string) string {
	if raw == "" {
		return "~"
	}
	if raw == "." {
		return "~002E"
	}
	if raw == ".." {
		return "~002E~002E"
	}
	var out strings.Builder
	for _, code := range utf16.Encode([]rune(raw)) {
		if code < 0x80 && isSafeByte(byte(code)) {
			out.WriteByte(byte(code))
		} else {
			fmt.Fprintf(&out, "~%04X", code)
		}
	}
	return out.String()
}

func isSafeByte(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-'
}

// SessionDir derives the stable session-scoped directory under a spill root.
func SessionDir(root, sessionID string) string {
	sum := sha256.Sum256([]byte(sessionID))
	return filepath.Join(root, "session-"+hex.EncodeToString(sum[:])[:12])
}

// SaveTextOptions are the inputs needed to save a local spill file.
type SaveTextOptions struct {
	Root          string
	SessionID     string
	SuggestedName string
	Content       string
}

// SavedText is a written spill file.
type SavedText struct {
	// Path is the absolute saved path.
	Path string
	// Bytes is the UTF-8 content length.
	Bytes int
}

// SaveTextFile writes text to a fresh 0600 file below its private (0700)
// session directory.
func SaveTextFile(options SaveTextOptions) (SavedText, error) {
	dir := SessionDir(options.Root, options.SessionID)
	var raw [6]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return SavedText{}, err
	}
	path := filepath.Join(dir, hex.EncodeToString(raw[:])+"-"+EncodeSegment(options.SuggestedName))
	var file *os.File
	for {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return SavedText{}, err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			file = f
			break
		}
		// The directory was pruned between mkdir and open: retry.
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		return SavedText{}, err
	}
	_, err := file.WriteString(options.Content)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return SavedText{}, err
	}
	return SavedText{Path: path, Bytes: len(options.Content)}, nil
}
