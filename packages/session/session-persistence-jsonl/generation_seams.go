// Go-only test seams for the generation runtime.
//
// DSH's generation.spec.ts drives every publication failure through the
// deterministic runtime of src/testing/generation.ts, whose
// JsonlGenerationRuntimeOverrides take a partial filesystem (open/readFile/
// readdir/stat/lstat/link/rm), a platform, a Windows no-overwrite publication
// primitive and a barrier. Go has no injected-filesystem runtime, so this file
// is that runtime's Go peer: every hook below is nil in production, and each
// nil hook calls the real os primitive. A test installs only the operations it
// needs, exactly like DSH's `fs: { ... }` overrides — the rest of the run stays
// the real filesystem, so migration, verification and publication are the
// production ones.
//
// The hooks are:
//   - open/readFile/readDir/lstat/stat/remove/link: the DSH GenerationFileSystem
//     surface (a failing stage write or close, a case-insensitive directory
//     entry, a vanished exclusive winner, a readFile spy);
//   - publish: the POSIX exclusive publication (link);
//   - platform + publishNewWin32: the Windows branch (MoveFileExW no-overwrite
//     move and its missing directory sync);
//   - syncStage/stageToken/syncDir/statTarget: the single-operation seams the
//     earlier ports of generation.spec.ts already used.

package sessionpersistencejsonl

import (
	"os"
	"runtime"
)

// generationSeams overrides single generation-runtime operations in tests.
var generationSeams struct {
	// open replaces the staging-file open (DSH `fs.open`).
	open func(path string, flag int, perm os.FileMode) (*os.File, error)
	// writeStage replaces the staging-file write (DSH `handle.writeFile`).
	writeStage func(file *os.File, data []byte) error
	// closeStage replaces the staging-file close (DSH `handle.close`).
	closeStage func(file *os.File) error
	// readFile replaces whole-file reads (DSH `fs.readFile`).
	readFile func(path string) ([]byte, error)
	// readDir replaces directory listings (DSH `fs.readdir`).
	readDir func(dir string) ([]os.DirEntry, error)
	// lstat replaces the target lstat (DSH `fs.lstat`).
	lstat func(path string) (os.FileInfo, error)
	// stat replaces identity stats (DSH `fs.stat`).
	stat func(path string) (JsonlPhysicalIdentity, error)
	// remove replaces temporary removal (DSH `fs.rm`).
	remove func(path string) error
	// publish replaces the exclusive publication primitive (link(2) on POSIX).
	publish func(staged, current string) error
	// platform overrides the platform the publication branch reads.
	platform string
	// publishNewWin32 replaces the Windows no-overwrite move.
	publishNewWin32 func(staged, current string) error
	// syncStage replaces the staging file's fsync.
	syncStage func(file *os.File, path string) error
	// stageToken replaces the random suffix of a staging file name.
	stageToken func(n int) string
	// syncDir replaces the directory fsync that follows publication.
	syncDir func(dir string) error
	// statTarget replaces the stat of a just-published current generation.
	statTarget func(path string) (JsonlPhysicalIdentity, error)
}

// generationPlatform is DSH's `process.platform` as the runtime sees it.
func generationPlatform() string {
	if generationSeams.platform != "" {
		return generationSeams.platform
	}
	switch runtime.GOOS {
	case "windows":
		return "win32"
	case "darwin":
		return "darwin"
	default:
		return runtime.GOOS
	}
}

func openGenerationFile(path string, flag int, perm os.FileMode) (*os.File, error) {
	if hook := generationSeams.open; hook != nil {
		return hook(path, flag, perm)
	}
	return os.OpenFile(path, flag, perm)
}

func writeGenerationStage(file *os.File, data []byte) error {
	if hook := generationSeams.writeStage; hook != nil {
		return hook(file, data)
	}
	_, err := file.Write(data)
	return err
}

func closeGenerationStage(file *os.File) error {
	if hook := generationSeams.closeStage; hook != nil {
		return hook(file)
	}
	return file.Close()
}

func readGenerationFile(path string) ([]byte, error) {
	if hook := generationSeams.readFile; hook != nil {
		return hook(path)
	}
	return os.ReadFile(path)
}

func readGenerationDir(dir string) ([]os.DirEntry, error) {
	if hook := generationSeams.readDir; hook != nil {
		return hook(dir)
	}
	return os.ReadDir(dir)
}

func lstatGenerationTarget(path string) (os.FileInfo, error) {
	if hook := generationSeams.lstat; hook != nil {
		return hook(path)
	}
	return os.Lstat(path)
}

func removeGenerationFile(path string) error {
	if hook := generationSeams.remove; hook != nil {
		return hook(path)
	}
	return os.Remove(path)
}

func syncStageFile(file *os.File, path string) error {
	if hook := generationSeams.syncStage; hook != nil {
		return hook(file, path)
	}
	return file.Sync()
}

func stageToken(n int) string {
	if hook := generationSeams.stageToken; hook != nil {
		return hook(n)
	}
	return randomToken(n)
}

// publishCurrentGeneration is DSH's publishCurrentExclusive primitive: on
// Windows the write-through no-overwrite move, on POSIX the exclusive link.
func publishCurrentGeneration(staged, current string) error {
	if generationPlatform() == "win32" {
		if hook := generationSeams.publishNewWin32; hook != nil {
			return hook(staged, current)
		}
		return publishNewFile(staged, current)
	}
	if hook := generationSeams.publish; hook != nil {
		return hook(staged, current)
	}
	return publishNewFile(staged, current)
}

func syncDirectory(dir string) error {
	if hook := generationSeams.syncDir; hook != nil {
		return hook(dir)
	}
	return syncDir(dir)
}

func statPublished(path string) (JsonlPhysicalIdentity, error) {
	if hook := generationSeams.statTarget; hook != nil {
		return hook(path)
	}
	return statIdentity(path)
}
