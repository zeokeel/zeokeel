// Port of DSH packages/host/open-in-app/src/icons.ts.
//
// Host icon extraction for resolved open-in-app applications, one strategy
// per platform: macOS converts the resolved bundle's `.icns` to a 128px PNG
// (`plutil` + `sips`); Windows extracts the resolved executable's associated
// icon as a 32px PNG through a generated PowerShell script; Linux follows the
// spec's desktop entry `Icon=` key into the hicolor theme and pixmaps
// directories. Every failure resolves nil and the icon route answers 404.

package openinapp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	nativecommand "github.com/zeokeel/zeokeel/packages/util/native-command"
)

// OpenInAppIcon is one extracted icon: raw bytes plus the media type the
// route serves (`image/png` or `image/svg+xml`).
type OpenInAppIcon struct {
	Bytes       []byte
	ContentType string
}

func extractBundleIconPng(bundlePath string, timeoutMs int, internals ResolvedInternals) []byte {
	resources := filepath.Join(bundlePath, "Contents", "Resources")
	iconFile := ""
	if plistJSON, ok := output("plutil", []string{"-convert", "json", "-o", "-", filepath.Join(bundlePath, "Contents", "Info.plist")}, timeoutMs, internals); ok {
		var plist map[string]any
		if json.Unmarshal([]byte(plistJSON), &plist) == nil {
			if declared, ok := plist["CFBundleIconFile"].(string); ok && declared != "" {
				iconFile = declared
				if !strings.HasSuffix(declared, ".icns") {
					iconFile = declared + ".icns"
				}
			}
		}
	}
	if iconFile == "" {
		entries, err := os.ReadDir(resources)
		if err != nil {
			return nil
		}
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".icns") {
				iconFile = entry.Name()
				break
			}
		}
	}
	if iconFile == "" {
		return nil
	}
	icns := filepath.Join(resources, iconFile)
	if _, err := os.Stat(icns); err != nil {
		return nil
	}
	workDir, err := os.MkdirTemp("", "dsh-open-in-app-")
	if err != nil {
		return nil
	}
	defer os.RemoveAll(workDir)
	outPng := filepath.Join(workDir, "icon.png")
	if _, ok := output("sips", []string{"-s", "format", "png", "-Z", "128", icns, "--out", outPng}, timeoutMs, internals); !ok {
		return nil
	}
	data, err := os.ReadFile(outPng)
	if err != nil {
		return nil
	}
	return data
}

// ExtractIconPs1 is the associated-icon extraction script.
var ExtractIconPs1 = strings.Join([]string{
	`param([string]$Source, [string]$Target)`,
	`$ErrorActionPreference = "Stop"`,
	`Add-Type -AssemblyName System.Drawing`,
	`$icon = [System.Drawing.Icon]::ExtractAssociatedIcon($Source)`,
	`if ($null -eq $icon) { exit 1 }`,
	`$bitmap = $icon.ToBitmap()`,
	`$bitmap.Save($Target, [System.Drawing.Imaging.ImageFormat]::Png)`,
	``,
}, "\n")

func extractExecutableIconPng(executablePath string, timeoutMs int, internals ResolvedInternals) []byte {
	workDir, err := os.MkdirTemp("", "dsh-open-in-app-")
	if err != nil {
		return nil
	}
	defer os.RemoveAll(workDir)
	script := filepath.Join(workDir, "extract-icon.ps1")
	outPng := filepath.Join(workDir, "icon.png")
	if err := os.WriteFile(script, []byte(ExtractIconPs1), 0o644); err != nil {
		return nil
	}
	if _, ok := output("powershell.exe", []string{
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script, executablePath, outPng,
	}, timeoutMs, internals); !ok {
		return nil
	}
	data, err := os.ReadFile(outPng)
	if err != nil {
		return nil
	}
	return data
}

func extractLinuxIcon(desktopID string, internals ResolvedInternals) *OpenInAppIcon {
	entry, ok := FindDesktopEntry(desktopID, internals)
	if !ok || entry.Icon == nil || *entry.Icon == "" {
		return nil
	}
	icon := nativecommand.DesktopApplicationIcon(*entry.Icon, XdgDataDirectories(internals))
	if icon == nil {
		return nil
	}
	return &OpenInAppIcon{Bytes: icon.Bytes, ContentType: icon.ContentType}
}

// ExtractAppIcon extracts one resolved application's icon on this host; nil
// when this host serves none.
func ExtractAppIcon(app OpenInAppApp, resolved *OpenInAppResolvedLaunch, timeoutMs int, internals OpenInAppInternals) (*OpenInAppIcon, error) {
	completed, err := ResolveInternals(internals)
	if err != nil {
		return nil, err
	}
	if completed.Platform == "linux" {
		spec := SpecFor(app, completed.Platform)
		if spec == nil || spec.DesktopID == "" {
			return nil, nil
		}
		return extractLinuxIcon(spec.DesktopID, completed), nil
	}
	if resolved.Icon == nil {
		return nil, nil
	}
	var bytes []byte
	if resolved.Icon.Kind == IconAppBundle {
		bytes = extractBundleIconPng(resolved.Icon.Path, timeoutMs, completed)
	} else {
		bytes = extractExecutableIconPng(resolved.Icon.Path, timeoutMs, completed)
	}
	if bytes == nil {
		return nil, nil
	}
	return &OpenInAppIcon{Bytes: bytes, ContentType: "image/png"}, nil
}
