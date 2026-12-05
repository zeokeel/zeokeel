// Port of DSH packages/experimental/cua-macos/src/native-build.ts:
// source-checkout preparation and installed application resolution.

package cuamacos

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// NativeArchitecture is one architecture name used by the native payload.
type NativeArchitecture string

// Supported architecture names.
const (
	ArchArm64 NativeArchitecture = "arm64"
	ArchX64   NativeArchitecture = "x64"
)

// NativeHostArchitecture validates the host before preparing an application.
// platform and architecture use Node's `process.platform`/`process.arch`
// vocabulary (see HostPlatform and HostArchitecture).
func NativeHostArchitecture(platform, architecture string) (NativeArchitecture, error) {
	if platform != "darwin" || (architecture != "arm64" && architecture != "x64") {
		return "", errors.New("The macOS Computer Use provider requires macOS on Apple silicon or Intel")
	}
	return NativeArchitecture(architecture), nil
}

// receiptBundle is the receipt's generation pattern (DSH zod regex).
var receiptBundle = regexp.MustCompile(`^[a-f0-9]{64}$`)

// receiptIssue renders one zod 4 issue list the way DSH's ZodError message
// prints it (JSON with two-space indentation).
func receiptIssue(issue map[string]any) error {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	_ = encoder.Encode([]any{issue})
	return &ReceiptError{Message: strings.TrimSuffix(buffer.String(), "\n")}
}

// ReceiptError is a rejected `current.json` (DSH ZodError).
type ReceiptError struct{ Message string }

func (e *ReceiptError) Error() string { return e.Message }

// parseReceipt validates `{ bundle }` strictly, as DSH's
// `z.object({ bundle: z.string().regex(...) }).strict()` does.
func parseReceipt(raw []byte) (string, error) {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", err
	}
	object, ok := value.(map[string]any)
	if !ok {
		return "", receiptIssue(map[string]any{"expected": "object", "code": "invalid_type", "path": []any{},
			"message": "Invalid input: expected object, received " + jsTypeName(value)})
	}
	bundle, present := object["bundle"]
	text, isString := bundle.(string)
	switch {
	case !present:
		return "", receiptIssue(map[string]any{"expected": "string", "code": "invalid_type", "path": []any{"bundle"},
			"message": "Invalid input: expected string, received undefined"})
	case !isString:
		return "", receiptIssue(map[string]any{"expected": "string", "code": "invalid_type", "path": []any{"bundle"},
			"message": "Invalid input: expected string, received " + jsTypeName(bundle)})
	case !receiptBundle.MatchString(text):
		return "", receiptIssue(map[string]any{"origin": "string", "code": "invalid_format", "format": "regex",
			"pattern": "/^[a-f0-9]{64}$/", "path": []any{"bundle"}, "message": "Invalid string: must match pattern /^[a-f0-9]{64}$/"})
	}
	for key := range object {
		if key != "bundle" {
			return "", receiptIssue(map[string]any{"code": "unrecognized_keys", "keys": unknownKeys(object), "path": []any{},
				"message": "Unrecognized key: \"" + key + "\""})
		}
	}
	return text, nil
}

// unknownKeys lists the receipt's extra members.
func unknownKeys(object map[string]any) []string {
	keys := []string{}
	for key := range object {
		if key != "bundle" {
			keys = append(keys, key)
		}
	}
	return keys
}

// jsTypeName is zod's received-type word for a decoded JSON value.
func jsTypeName(value any) string {
	switch value.(type) {
	case nil:
		return "null"
	case []any:
		return "array"
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "boolean"
	}
	return "object"
}

// NativeExecutablePath resolves the executable selected by a packaged or
// source-build receipt. variant is "release" or "dev".
func NativeExecutablePath(directory string, variant string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(directory, "current.json"))
	if err != nil {
		return "", err
	}
	bundle, err := parseReceipt(raw)
	if err != nil {
		return "", err
	}
	application := "DSH Computer Use.app"
	if variant == "dev" {
		application = "DSH Computer Use Dev.app"
	}
	executable := filepath.Join(directory, bundle, application, "Contents", "MacOS", "dsh-cua-native")
	if err := accessExecutable(executable); err != nil {
		return "", err
	}
	return executable, nil
}

// NativeBuildSpec is one preparation request.
type NativeBuildSpec struct {
	PackageRoot   string
	Architecture  NativeArchitecture
	SourceSigning SourceSigning
	Subprocess    subprocess.Runtime
	Signal        context.Context
	TimeoutMs     float64
	GraceMs       float64
}

// IsSourcePackage recognizes a repository-owned package location.
func IsSourcePackage(packageRoot string) (bool, error) {
	return cua.SourceNativePackage(packageRoot, filepath.FromSlash("packages/experimental/cua-macos"))
}

// BuildNativeExecutable builds and signs the development helper application.
func BuildNativeExecutable(spec NativeBuildSpec) (string, error) {
	nativeRoot := filepath.Join(spec.PackageRoot, "native")
	directory := filepath.Join(nativeRoot, ".build", "prepared", string(spec.Architecture))
	signing := []string{"--identity", "-"}
	if !spec.SourceSigning.AdHoc {
		signing = []string{"--identity", spec.SourceSigning.Identity, "--keychain", spec.SourceSigning.Keychain}
	}
	argv := []string{"/usr/bin/xcrun", "python3", filepath.Join(nativeRoot, "build_app.py"),
		"--scratch-path", filepath.Join(nativeRoot, ".build", "runtime-"+string(spec.Architecture)),
		"--output-directory", directory, "--arch", archName(spec.Architecture), "--variant", "dev"}
	argv = append(argv, signing...)
	return cua.BuildNativeExecutable(cua.NativeCompilerBuild{
		PackageRoot: spec.PackageRoot, Subprocess: spec.Subprocess, Signal: spec.Signal,
		TimeoutMs: spec.TimeoutMs, GraceMs: spec.GraceMs,
		Argv:     argv,
		LockPath: filepath.Join(nativeRoot, ".build", "application-build"),
		ResolveExecutable: func() (string, error) {
			return NativeExecutablePath(directory, "dev")
		},
	})
}

func archName(architecture NativeArchitecture) string {
	if architecture == ArchX64 {
		return "x86_64"
	}
	return "arm64"
}

// RootEnv overrides the installation root holding native/bin.
const RootEnv = "ZEOKEEL_CUA_MACOS_ROOT"

// PackageRoot resolves the installation root that owns native/bin. Go has no
// npm package layout, so the root is the executable's directory unless the
// environment names one; a DSH source checkout is still recognized for
// source builds.
func PackageRoot() (string, error) {
	if value := strings.TrimSpace(os.Getenv(RootEnv)); value != "" {
		return filepath.Abs(value)
	}
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Dir(executable), nil
}

// MissingHelperError is an installation without the signed helper; Cause is
// the failed receipt read.
type MissingHelperError struct {
	Directory string
	Cause     error
}

func (e *MissingHelperError) Error() string {
	return "Computer use helper application is missing from " + e.Directory + "; this installation does not include the signed helper"
}

// Unwrap exposes the receipt read failure (DSH `{ cause }`).
func (e *MissingHelperError) Unwrap() error { return e.Cause }

// PrepareNativeExecutable prepares source builds and resolves installed
// payloads. A package inside an Electron `app.asar` archive reads its
// application from the sibling `app.asar.unpacked` directory.
func PrepareNativeExecutable(spec NativeBuildSpec) (string, error) {
	if source, err := IsSourcePackage(spec.PackageRoot); err != nil {
		return "", err
	} else if source {
		return BuildNativeExecutable(spec)
	}
	directory := filepath.Join(unpacked(spec.PackageRoot), "native", "bin", "darwin-"+string(spec.Architecture))
	executable, err := NativeExecutablePath(directory, "release")
	if err != nil {
		var pathError *os.PathError
		if errors.As(err, &pathError) && errors.Is(pathError.Err, os.ErrNotExist) &&
			filepath.Clean(pathError.Path) == filepath.Join(directory, "current.json") {
			return "", &MissingHelperError{Directory: directory, Cause: err}
		}
		return "", err
	}
	if spec.Signal != nil && spec.Signal.Err() != nil {
		return "", context.Cause(spec.Signal)
	}
	return executable, nil
}

// asarSegment is DSH's `/([\\/])app\.asar(?=[\\/])/u` (first match only).
var asarSegment = regexp.MustCompile(`[\\/]app\.asar[\\/]`)

// unpacked maps an Electron app.asar package root to its unpacked payload.
func unpacked(root string) string {
	location := asarSegment.FindStringIndex(root)
	if location == nil {
		return root
	}
	end := location[1] - 1
	return root[:end] + ".unpacked" + root[end:]
}

// formatMs renders a millisecond value the way JavaScript prints numbers.
func formatMs(value float64) string {
	return fmt.Sprint(jsNumber(value))
}

// jsNumber keeps integral millisecond values free of a decimal point.
func jsNumber(value float64) any {
	if value == float64(int64(value)) {
		return int64(value)
	}
	return value
}

// HostPlatform is Node's `process.platform`.
func HostPlatform() string {
	switch runtime.GOOS {
	case "windows":
		return "win32"
	}
	return runtime.GOOS
}

// HostArchitecture is Node's `process.arch`.
func HostArchitecture() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x64"
	case "386":
		return "ia32"
	}
	return runtime.GOARCH
}
