//go:build windows

// Port of the Windows publication helper of DSH
// session-persistence-sqlite/src/win32.ts, which is the same file as the JSONL
// backend's: routing records and cold archives publish through the shared
// MoveFileExW(MOVEFILE_WRITE_THROUGH) implementation so the check and the move
// are one write-through rename instead of a stat followed by a rename.

package sessionpersistencesqlite

import jsonl "github.com/zeokeel/zeokeel/packages/session/session-persistence-jsonl"

// publishNew publishes the synced staging file under a new name; the move is
// write-through and never replaces an existing destination.
func publishNew(staging, destination string) error {
	return jsonl.PublishNewFileWin32(staging, destination)
}

// syncDirectory is implicit: MOVEFILE_WRITE_THROUGH flushes the directory
// entry when the move completes.
func syncDirectory(string) error { return nil }
