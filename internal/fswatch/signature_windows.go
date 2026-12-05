//go:build windows

package fswatch

import "io/fs"

func signatureOf(info fs.FileInfo) signature {
	return signature{dir: info.IsDir(), mode: info.Mode(), size: info.Size(), mtime: info.ModTime().UnixNano()}
}
