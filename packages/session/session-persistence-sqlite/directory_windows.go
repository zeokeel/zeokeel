//go:build windows

// Port of the Windows half of DSH session-persistence-sqlite's
// ensureDurableDirectory: each missing directory is published through the
// shared MoveFileExW staging move, because Windows exposes no parent-directory
// fsync.

package sessionpersistencesqlite

import jsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"

// ensureDirectory creates target and every missing ancestor durably.
func (s *SqliteStore) ensureDirectory(target string) error {
	return jsonl.EnsureDurableDirectoryWin32(target)
}
