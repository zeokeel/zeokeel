// Port of DSH packages/shell/pwsh-local/src/resolve.ts.

package pwshlocal

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// CandidatePwshPaths lists well-known Windows PowerShell install locations
// plus PATH entries, newest first; a pure function of env on every platform.
// A nil env reads the process environment.
func CandidatePwshPaths(env map[string]string) []string {
	if env == nil {
		env = processEnv()
	}
	programFiles, ok := env["ProgramFiles"]
	if !ok {
		programFiles = `C:\Program Files`
	}
	systemRoot, ok := env["SystemRoot"]
	if !ok {
		systemRoot = `C:\Windows`
	}
	candidates := []string{filepath.Join(programFiles, "PowerShell", "7", "pwsh.exe")}
	// Microsoft Store installs (and any user-added location) live on PATH;
	// entries may carry surrounding quotes from `setx`-style definitions.
	for _, entry := range strings.Split(env["PATH"], ";") {
		trimmed := strings.TrimSpace(entry)
		trimmed = strings.TrimPrefix(trimmed, `"`)
		trimmed = strings.TrimSuffix(trimmed, `"`)
		if trimmed == "" {
			continue
		}
		candidates = append(candidates, filepath.Join(trimmed, "pwsh.exe"))
	}
	// Windows PowerShell 5.1 remains the last-resort fallback on legacy hosts.
	return append(candidates, filepath.Join(systemRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe"))
}

func processEnv() map[string]string {
	env := map[string]string{}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	return env
}

// candidateExists reports whether a candidate can be spawned: lstat sees the
// entry itself (the Store app execution alias) instead of following reparse
// points. Node reports that alias as a symlink or a plain file; Go reports a
// non-symlink reparse point as irregular, which is accepted for the same
// entry. A real directory never matches.
func candidateExists(candidate string) bool {
	info, err := os.Lstat(candidate)
	if err != nil {
		return false
	}
	mode := info.Mode()
	return mode.IsRegular() || mode&fs.ModeSymlink != 0 || (mode&fs.ModeIrregular != 0 && !mode.IsDir())
}

// ResolvePwshPath resolves the pwsh executable this executor spawns: an
// explicit configured path verbatim; on win32 the first existing well-known
// location; else `pwsh` for PATH resolution. env nil reads the process
// environment; platform "" is the process platform (node names).
func ResolvePwshPath(configured string, env map[string]string, platform string) string {
	if configured != "" {
		return configured
	}
	if platform == "" {
		platform = runtime.GOOS
		if platform == "windows" {
			platform = "win32"
		}
	}
	if platform == "win32" {
		for _, candidate := range CandidatePwshPaths(env) {
			if candidateExists(candidate) {
				return candidate
			}
		}
	}
	return "pwsh"
}
