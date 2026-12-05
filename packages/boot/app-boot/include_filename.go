// Port of DSH packages/boot/app-boot/src/include-filename.ts.
//
// Resolve an Include `path` to the file the Include plugin reads.

package appboot

import (
	"errors"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// driveLetter is a Windows drive-letter path, e.g. `C:\app\cordis.yml` or `C:/app/cordis.yml`.
var driveLetter = regexp.MustCompile(`^[A-Za-z]:[\\/]`)

// IncludeFilename resolves an Include `path` as the vendored Include does: on
// Windows a drive-letter path is a file path, and every other path is a URL
// reference resolved against the owning tree's base URL. platform uses Node's
// spelling (`win32`).
func IncludeFilename(p, baseURL, platform string) (string, error) {
	windows := platform == "win32"
	if windows && driveLetter.MatchString(p) {
		return strings.ReplaceAll(p, "/", `\`), nil
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return "", err
	}
	ref, err := url.Parse(strings.ReplaceAll(p, `\`, "/"))
	if err != nil {
		return "", err
	}
	resolved := base.ResolveReference(ref)
	if resolved.Scheme != "file" {
		return "", errors.New("The URL must be of scheme file")
	}
	file := path.Clean(resolved.Path)
	if windows {
		file = strings.TrimPrefix(file, "/")
		return strings.ReplaceAll(file, "/", `\`), nil
	}
	return filepath.FromSlash(file), nil
}

// fileURL renders an absolute path as a `file://` URL (Node pathToFileURL).
func fileURL(p string) string {
	slashed := filepath.ToSlash(p)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}
