// Port of DSH packages/experimental/sandbox-policy-git/src/linked-worktree.ts.
//
// The Git directory a linked worktree shares with its repository, read
// through the execution-world filesystem. The module holds no state.

package sandboxpolicygit

import (
	"context"
	"path/filepath"
	"strings"
	"unicode/utf8"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
)

// PointerBytes is the byte cap of one pointer file, which holds one path
// line; `PATH_MAX` is 4096 on Linux and 1024 on macOS.
const PointerBytes = 8192

// LinkedWorktree is a linked worktree's shared Git directory and the
// directory inside it that names the worktree.
type LinkedWorktree struct {
	// Common is the canonical Git directory shared by every checkout of the repository.
	Common string `json:"common"`
	// Administration is the canonical `<common>/worktrees/<name>` directory
	// whose pointer files name the worktree.
	Administration string `json:"administration"`
}

// Within reports whether canonical path is canonical root or lies below it;
// the test is lexical (DSH `path.relative`).
func Within(root, path string) bool {
	rest, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rest == "." || (rest != ".." && !strings.HasPrefix(rest, ".."+string(filepath.Separator)) && !filepath.IsAbs(rest))
}

// isJSWhitespace is the set String.prototype.trim removes.
func isJSWhitespace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return r >= 0x2000 && r <= 0x200A
}

// decodeText is `new TextDecoder().decode(bytes)`: a leading BOM is dropped
// and every maximal invalid subpart becomes one U+FFFD (WHATWG UTF-8).
func decodeText(data []byte) string {
	var text string
	if utf8.Valid(data) {
		text = string(data)
	} else {
		var out strings.Builder
		for index := 0; index < len(data); {
			r, size := utf8.DecodeRune(data[index:])
			if r != utf8.RuneError || size > 1 {
				out.WriteRune(r)
				index += size
				continue
			}
			out.WriteRune(utf8.RuneError)
			index += maximalSubpart(data[index:])
		}
		text = out.String()
	}
	return strings.TrimPrefix(text, "\uFEFF")
}

// maximalSubpart is the length of the invalid prefix consumed as one U+FFFD.
func maximalSubpart(data []byte) int {
	lead := data[0]
	var need int
	lower, upper := byte(0x80), byte(0xbf)
	switch {
	case lead >= 0xc2 && lead <= 0xdf:
		need = 1
	case lead == 0xe0:
		need, lower = 2, 0xa0
	case lead >= 0xe1 && lead <= 0xec, lead == 0xee, lead == 0xef:
		need = 2
	case lead == 0xed:
		need, upper = 2, 0x9f
	case lead == 0xf0:
		need, lower = 3, 0x90
	case lead >= 0xf1 && lead <= 0xf3:
		need = 3
	case lead == 0xf4:
		need, upper = 3, 0x8f
	default:
		return 1
	}
	consumed := 1
	for seen := 0; seen < need && consumed < len(data); seen++ {
		b := data[consumed]
		if b < lower || b > upper {
			break
		}
		lower, upper = 0x80, 0xbf
		consumed++
	}
	return consumed
}

// gitdirTarget is `/^gitdir:[ \t]*(.+?)[ \t\r]*$/m.exec(text)?.[1]`: the
// first line, split at every JavaScript line terminator, that starts with
// `gitdir:` and holds at least one character after it.
func gitdirTarget(text string) (string, bool) {
	start := 0
	for i := 0; i <= len(text); {
		end := len(text)
		size := 0
		if i < len(text) {
			r, n := utf8.DecodeRuneInString(text[i:])
			if r != '\n' && r != '\r' && r != 0x2028 && r != 0x2029 {
				i += n
				continue
			}
			end, size = i, n
		}
		if target, ok := gitdirLine(text[start:end]); ok {
			return target, true
		}
		if end == len(text) {
			break
		}
		i = end + size
		start = i
	}
	return "", false
}

// gitdirLine matches one line holding no line terminator.
func gitdirLine(line string) (string, bool) {
	rest, ok := strings.CutPrefix(line, "gitdir:")
	if !ok || rest == "" {
		return "", false
	}
	trimmed := strings.TrimRight(strings.TrimLeft(rest, " \t"), " \t")
	if trimmed == "" {
		// `[ \t]*` gives back its last character so `.+?` can match it.
		return rest[len(rest)-1:], true
	}
	return trimmed, true
}

// pointer is the trimmed text of the regular file name in directory; "" when
// it is not a regular file or is blank. A file above PointerBytes fails with
// the filesystem's `FS_TOO_LARGE`.
func pointer(c context.Context, fs dshfs.FileSystem, name, directory string) (string, error) {
	info, err := fs.Lstat(c, name, dshfs.ResolveOptions{Cwd: directory})
	if err != nil {
		return "", err
	}
	if info == nil || info.Type != "file" {
		return "", nil
	}
	target, err := fs.Resolve(c, name, dshfs.ResolveOptions{Cwd: directory})
	if err != nil {
		return "", err
	}
	data, err := fs.ReadBytes(c, target, PointerBytes)
	if err != nil {
		return "", err
	}
	return strings.TrimFunc(decodeText(data), isJSWhitespace), nil
}

// DirectoryAt resolves path (absolute, or relative to cwd) to the existing
// directory it names; ok is false when it names no existing directory.
func DirectoryAt(c context.Context, fs dshfs.FileSystem, path, cwd string) (string, bool, error) {
	target, err := fs.Resolve(c, path, dshfs.ResolveOptions{Cwd: cwd})
	if err != nil {
		return "", false, err
	}
	info, err := fs.Stat(c, target)
	if err != nil {
		return "", false, err
	}
	if info == nil || info.Type != "directory" {
		return "", false, nil
	}
	return fs.ProcessPath(target), true, nil
}

// gitDirectory reports whether common holds the entries Git requires of a
// repository's Git directory: `HEAD`, `objects`, and `refs`.
func gitDirectory(c context.Context, fs dshfs.FileSystem, common string) (bool, error) {
	want := []struct{ name, kind string }{{"HEAD", "file"}, {"objects", "directory"}, {"refs", "directory"}}
	ok := true
	for _, entry := range want {
		info, err := fs.Lstat(c, entry.name, dshfs.ResolveOptions{Cwd: common})
		if err != nil {
			return false, err
		}
		if info == nil || info.Type != entry.kind {
			ok = false
		}
	}
	return ok, nil
}

// FindLinkedWorktree finds the Git directory that the linked worktree at
// root shares with its repository (DSH `linkedWorktree`).
//
// The files below root are writable by whoever works in it, so its `.git`
// file alone names nothing. The result is a Git directory whose own files
// name root as one of its worktrees, in the layout `git worktree add`
// writes: `<root>/.git` points at `<common>/worktrees/<name>`, whose
// `commondir` resolves to `<common>` and whose `gitdir` resolves to
// `<root>/.git`, and `<common>` holds `HEAD`, `objects`, and `refs`. A
// `<common>` that contains root or lies inside it yields nothing. The main
// checkout, a subdirectory of a checkout, and a submodule checkout yield
// nothing (nil). It fails with the filesystem's `FS_TOO_LARGE` error when a
// pointer file exceeds the byte cap.
func FindLinkedWorktree(c context.Context, fs dshfs.FileSystem, root string) (*LinkedWorktree, error) {
	checkout, ok, err := DirectoryAt(c, fs, root, root)
	if err != nil || !ok {
		return nil, err
	}
	text, err := pointer(c, fs, ".git", checkout)
	if err != nil {
		return nil, err
	}
	target, ok := gitdirTarget(text)
	if !ok {
		return nil, nil
	}
	administration, ok, err := DirectoryAt(c, fs, target, checkout)
	if err != nil || !ok {
		return nil, err
	}
	if filepath.Base(filepath.Dir(administration)) != "worktrees" {
		return nil, nil
	}
	common := filepath.Dir(filepath.Dir(administration))
	commonPointer, err := pointer(c, fs, "commondir", administration)
	if err != nil || commonPointer == "" {
		return nil, err
	}
	named, ok, err := DirectoryAt(c, fs, commonPointer, administration)
	if err != nil {
		return nil, err
	}
	if !ok || named != common {
		return nil, nil
	}
	back, err := pointer(c, fs, "gitdir", administration)
	if err != nil || back == "" {
		return nil, err
	}
	backTarget, err := fs.Resolve(c, back, dshfs.ResolveOptions{Cwd: administration})
	if err != nil {
		return nil, err
	}
	if fs.ProcessPath(backTarget) != filepath.Join(checkout, ".git") {
		return nil, nil
	}
	if Within(common, checkout) || Within(checkout, common) {
		return nil, nil
	}
	shaped, err := gitDirectory(c, fs, common)
	if err != nil || !shaped {
		return nil, err
	}
	return &LinkedWorktree{Common: common, Administration: administration}, nil
}
