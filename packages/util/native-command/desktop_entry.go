// Port of DSH packages/util/native-command/src/desktop-entry.ts.
//
// Shared XDG desktop-entry fields and icon lookup for directory and file
// application catalogs.

package nativecommand

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// DesktopIcon is decoded application icon bytes suitable for an image
// response or data URL.
type DesktopIcon struct {
	Bytes []byte
	// ContentType is `image/png` or `image/svg+xml`.
	ContentType string
}

var lineBreak = regexp.MustCompile(`\r?\n`)

// DesktopEntryFields reads the main desktop-entry section without
// interpreting executable commands; action sections are excluded.
func DesktopEntryFields(text string) map[string]string {
	main := false
	fields := map[string]string{}
	for _, line := range lineBreak.Split(text, -1) {
		trimmed := jsTrim(line)
		if strings.HasPrefix(trimmed, "[") {
			main = trimmed == "[Desktop Entry]"
			continue
		}
		if !main || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if separator := strings.IndexByte(trimmed, '='); separator > 0 {
			fields[jsTrim(trimmed[:separator])] = jsTrim(trimmed[separator+1:])
		}
	}
	return fields
}

// jsTrim is `String.prototype.trim` (Unicode white space and line
// terminators, including U+FEFF).
func jsTrim(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		switch r {
		case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
			return true
		}
		return r >= 0x2000 && r <= 0x200a
	})
}

// DesktopDataDirectories resolves XDG application and icon roots in desktop
// precedence order: data-home followed by system data directories. env is
// read with presence semantics (`??`): a set-but-empty XDG_DATA_HOME is used
// as is.
func DesktopDataDirectories(home string, env map[string]string) []string {
	dataHome, ok := env["XDG_DATA_HOME"]
	if !ok {
		dataHome = filepath.Join(home, ".local", "share")
	}
	dataDirs, ok := env["XDG_DATA_DIRS"]
	if !ok {
		dataDirs = "/usr/local/share:/usr/share"
	}
	directories := []string{dataHome}
	for _, directory := range strings.Split(dataDirs, ":") {
		if directory != "" {
			directories = append(directories, directory)
		}
	}
	return directories
}

// readIcon reads an installed PNG or SVG icon; absent paths and directories
// have no pixels.
func readIcon(path string) *DesktopIcon {
	contentType := ""
	switch {
	case strings.HasSuffix(path, ".png"):
		contentType = "image/png"
	case strings.HasSuffix(path, ".svg"):
		contentType = "image/svg+xml"
	default:
		return nil
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		// Missing or unreadable artwork does not remove an otherwise usable
		// application.
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return &DesktopIcon{Bytes: data, ContentType: contentType}
}

// DesktopApplicationIcon resolves an absolute icon path or an installed
// hicolor/pixmaps icon name. It returns nil when artwork is unavailable.
func DesktopApplicationIcon(name string, directories []string) *DesktopIcon {
	if filepath.IsAbs(name) {
		return readIcon(name)
	}
	for _, directory := range directories {
		for _, size := range []string{"512x512", "256x256", "128x128", "64x64", "48x48", "32x32"} {
			for _, extension := range []string{"png", "svg"} {
				if icon := readIcon(filepath.Join(directory, "icons", "hicolor", size, "apps", name+"."+extension)); icon != nil {
					return icon
				}
			}
		}
		if icon := readIcon(filepath.Join(directory, "icons", "hicolor", "scalable", "apps", name+".svg")); icon != nil {
			return icon
		}
		for _, extension := range []string{"png", "svg"} {
			if icon := readIcon(filepath.Join(directory, "pixmaps", name+"."+extension)); icon != nil {
				return icon
			}
		}
	}
	return nil
}
