// Port of DSH packages/identity/anonymous-user-id/src/index.ts.
//
// Per-harness-home anonymous user id shared by telemetry and feedback.
//
// The id is a random UUID persisted as a bare line in `.anonymous-user-id`
// inside the harness home resolved by homepaths.ResolveDshHome, and never
// derived from the hostname, network address, git remote, or any other
// identifying source. It is scoped to the harness home, not the machine: every
// process sharing one home reports the same id, and deleting the file mints a
// fresh identity on the next launch.
//
// The result is memoized per resolved file path: one process touches the disk
// once, and a file deleted mid-run keeps the process's id until the next
// launch.

package anonymoususerid

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/zeokeel/zeokeel/packages/util/brand"
	dshcrypto "github.com/zeokeel/zeokeel/packages/util/crypto"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
)

// AnonymousUserID is a harness-home-scoped anonymous user id (random UUID v4).
type AnonymousUserID string

// AnonymousUserIDFileName is the file inside the harness home storing the id:
// a bare UUID line, no wrapper format.
const AnonymousUserIDFileName = ".anonymous-user-id"

var uuidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Options are the ambient hooks for locating and generating the id; every
// field has a default.
type Options struct {
	// Env is consulted for the harness home variable; nil reads the process
	// environment.
	Env homepaths.Env
	// RandomUUID is the UUID generator; nil uses crypto.RandomUUID (test hook).
	RandomUUID func() string
}

// memo is the process-lifetime memo keyed by resolved file path, so distinct
// test homes never share an id.
var (
	memoMu sync.Mutex
	memo   = map[string]AnonymousUserID{}
)

// readPersistedID reads a valid persisted id, or false when absent/corrupt.
func readPersistedID(file string) (AnonymousUserID, bool) {
	data, err := os.ReadFile(file)
	if err != nil {
		// Absent or unreadable: the caller mints and persists a fresh id.
		return "", false
	}
	value := strings.TrimSpace(string(data))
	if !uuidPattern.MatchString(value) {
		return "", false
	}
	return brand.BrandString[AnonymousUserID](value), true
}

func writeFile(file, content string, flags int) error {
	handle, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|flags, 0o666)
	if err != nil {
		return err
	}
	_, writeErr := handle.WriteString(content)
	if closeErr := handle.Close(); writeErr == nil {
		writeErr = closeErr
	}
	return writeErr
}

// GetOrCreateAnonymousUserID returns the harness home's anonymous user id,
// creating and persisting one on first use. A concurrent first launch is
// settled by an exclusive-create write: the loser rereads the winner's id. (A
// reread landing in the winner's narrow create-to-write window can still
// yield two per-process ids for that run; the next launch converges on the
// persisted one.) Persistence is best-effort — a write failure (read-only
// home) still returns a usable id for the current run so feedback and
// telemetry are never blocked.
func GetOrCreateAnonymousUserID(options Options) AnonymousUserID {
	file := filepath.Join(homepaths.ResolveDshHome("", options.Env), AnonymousUserIDFileName)
	memoMu.Lock()
	defer memoMu.Unlock()
	if cached, ok := memo[file]; ok {
		return cached
	}

	id, ok := readPersistedID(file)
	if !ok {
		generate := options.RandomUUID
		if generate == nil {
			generate = dshcrypto.RandomUUID
		}
		created := AnonymousUserID(generate())
		err := os.MkdirAll(filepath.Dir(file), 0o777)
		if err == nil {
			err = writeFile(file, string(created)+"\n", os.O_EXCL|os.O_TRUNC)
		}
		if err == nil {
			id = created
		} else {
			// An exclusive-create refusal covers both a concurrent winner
			// and a pre-existing corrupt file: the reread adopts a valid
			// winner, and an invalid reread falls through to the overwrite
			// path. Other failures (read-only home) land there too, accepted
			// best-effort: an unwritable home only loses persistence.
			if id, ok = readPersistedID(file); !ok {
				_ = writeFile(file, string(created)+"\n", os.O_TRUNC)
				id = created
			}
		}
	}
	memo[file] = id
	return id
}
