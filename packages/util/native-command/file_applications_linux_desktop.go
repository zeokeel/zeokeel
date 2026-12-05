// Port of DSH packages/util/native-command/src/file-applications-linux.ts.
// (Renamed: a `_linux.go` suffix would make Go compile it on Linux only,
// while DSH runs this adapter wherever the injected platform is `linux`.)
//
// Linux file associations from GIO, with shared XDG metadata and artwork
// lookup.

package nativecommand

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// desktopFile finds a desktop id, including ids derived from nested
// application directories. Files at one level win over nested directories.
func desktopFile(root, id, directory string) string {
	entries, err := os.ReadDir(directory)
	if err != nil {
		// An absent XDG root contributes no applications.
		return ""
	}
	for _, entry := range entries {
		path := filepath.Join(directory, entry.Name())
		if entry.IsDir() {
			continue
		}
		relative, err := filepath.Rel(root, path)
		if err == nil && strings.Join(strings.Split(relative, string(filepath.Separator)), "-") == id {
			return path
		}
	}
	for _, entry := range entries {
		if entry.IsDir() {
			if found := desktopFile(root, id, filepath.Join(directory, entry.Name())); found != "" {
				return found
			}
		}
	}
	return ""
}

var (
	gioContentType        = regexp.MustCompile(`standard::content-type:\s*(\S+)`)
	gioDefaultApplication = regexp.MustCompile(`(?m)^Default application.*:\s*(.+\.desktop)\s*$`)
	gioListedApplication  = regexp.MustCompile(`^\s+.*\.desktop\s*$`)
	localeEncoding        = regexp.MustCompile(`\..*$`)
	localeTerritory       = regexp.MustCompile(`_.*`)
)

// firstSet is JS `a ?? b ?? …` over environment names.
func firstSet(env map[string]string, names ...string) (string, bool) {
	for _, name := range names {
		if value, ok := env[name]; ok {
			return value, true
		}
	}
	return "", false
}

// linuxFileApplications queries all registered file handlers from GIO
// without executing desktop-entry command text. It returns registered
// applications with the desktop's default marked.
func linuxFileApplications(ctx context.Context, path string, run NativeCommandRunner, env map[string]string) ([]NativeFileApplication, error) {
	info, err := run(ctx, "gio", []string{"info", "-a", "standard::content-type", path}, WindowHidden)
	if err != nil {
		return nil, err
	}
	match := gioContentType.FindStringSubmatch(info.Stdout)
	if match == nil {
		return nil, errors.New("GIO did not identify the file content type")
	}
	mime := match[1]
	result, err := run(ctx, "env", []string{"LC_ALL=C", "gio", "mime", mime}, WindowHidden)
	if err != nil {
		return nil, err
	}
	preferred := ""
	if found := gioDefaultApplication.FindStringSubmatch(result.Stdout); found != nil {
		preferred = found[1]
	}
	seen := map[string]bool{}
	var ids []string
	add := func(id string) {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if preferred != "" {
		add(preferred)
	}
	for _, line := range lineBreak.Split(result.Stdout, -1) {
		if gioListedApplication.MatchString(line) {
			add(jsTrim(line))
		}
	}
	home, ok := env["HOME"]
	if !ok {
		home, _ = os.UserHomeDir()
	}
	directories := DesktopDataDirectories(home, env)
	locale, _ := firstSet(env, "LC_ALL", "LC_MESSAGES", "LANG")
	locale = localeEncoding.ReplaceAllString(locale, "")
	applications := []NativeFileApplication{}
	for _, id := range ids {
		if ctx.Err() != nil {
			return nil, abortCause(ctx)
		}
		entryPath := ""
		for _, directory := range directories {
			entryPath = desktopFile(filepath.Join(directory, "applications"), id, filepath.Join(directory, "applications"))
			if entryPath != "" {
				break
			}
		}
		if entryPath == "" {
			continue
		}
		text, err := os.ReadFile(entryPath)
		if err != nil {
			return nil, err
		}
		fields := DesktopEntryFields(string(text))
		name, ok := fields["Name["+locale+"]"]
		if !ok {
			name, ok = fields["Name["+localeTerritory.ReplaceAllString(locale, "")+"]"]
		}
		if !ok {
			name, ok = fields["Name"]
		}
		if !ok || fields["Hidden"] == "true" {
			continue
		}
		application := NativeFileApplication{ID: entryPath, Name: name, Default: preferred != "" && id == preferred}
		if iconName, ok := fields["Icon"]; ok {
			if icon := DesktopApplicationIcon(iconName, directories); icon != nil {
				url := "data:" + icon.ContentType + ";base64," + base64.StdEncoding.EncodeToString(icon.Bytes)
				application.Icon = &url
			}
		}
		applications = append(applications, application)
	}
	return applications, nil
}
