// Package packaged is Go-only glue for files a DSH package reads from its
// own npm package directory (`new URL('../skills/<name>/SKILL.md',
// import.meta.url)`): the Go binary embeds them and writes them to a private
// temporary directory owned by the plugin's context, so consumers that take
// an absolute path still get a real file.
package packaged

import (
	"io/fs"
	"os"
	"path/filepath"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// Materialize copies the tree under dir of files into a new temporary
// directory named after pattern (os.MkdirTemp), removed when ctx unloads, and
// returns that directory; dir's own name is kept as the first segment, so
// `skills` lands at `<root>/skills`.
func Materialize(ctx cordis.Context, pattern string, files fs.FS, dir string) (string, error) {
	root, err := os.MkdirTemp("", pattern)
	if err != nil {
		return "", err
	}
	err = fs.WalkDir(files, dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(root, filepath.FromSlash(path))
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := fs.ReadFile(files, path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err == nil {
		_, err = ctx.Effect(func() cordis.Effect {
			return cordis.Effect{func() { _ = os.RemoveAll(root) }}
		})
	}
	if err != nil {
		_ = os.RemoveAll(root)
		return "", err
	}
	return root, nil
}
