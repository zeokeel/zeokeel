// Port of DSH packages/storage/storage-json/src/atomic.ts.
//
// Atomic whole-file replacement for the JSON backend.
//
// Publish protocol: write a same-directory temp file `.<uuid>.tmp` (mode
// 0600, exclusive create), fsync it, then rename() over the target. Rename is
// an atomic replace on POSIX and on Windows (MoveFileEx with
// MOVEFILE_REPLACE_EXISTING, as libuv and Go's os.Rename both use), and
// replacement is the intended semantic: a unit file has exactly one writer per
// process and last-write-wins is correct. After the rename the parent
// directory is fsynced on POSIX so the new entry is crash-durable.

package storagejson

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/zeokeel/zeokeel/packages/util/crypto"
)

// writeAtomic durably replaces path with data.
func writeAtomic(path string, data string) (err error) {
	tmp := filepath.Join(filepath.Dir(path), "."+string(crypto.RandomUUID())+".tmp")
	defer func() {
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	handle, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = handle.WriteString(data)
	if err == nil {
		err = handle.Sync()
	}
	if closeErr := handle.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		return err
	}
	return fsyncDirectory(filepath.Dir(path))
}

// fsyncDirectory persists directory-entry changes on POSIX; Windows skips
// this unsupported operation.
func fsyncDirectory(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	handle, err := os.Open(path)
	if err != nil {
		return err
	}
	err = handle.Sync()
	if closeErr := handle.Close(); err == nil {
		err = closeErr
	}
	return err
}
