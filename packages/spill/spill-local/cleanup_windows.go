//go:build windows

// Windows half of the cleanup.ts checks: POSIX ownership and modes have no
// equivalent, so directories are trusted and identity is the lower-cased path.

package spilllocal

import (
	"io/fs"
	"strings"
)

func isTrustedDirectory(stats fs.FileInfo) bool { return stats.IsDir() }

func rootIdentity(path string, _ fs.FileInfo) string { return strings.ToLower(path) }

func hasProtectedAncestors(string) (bool, error) { return true, nil }
