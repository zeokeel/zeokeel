// Port of DSH packages/experimental/cua-windows/src/native-build.ts:
// source-checkout compilation and installed helper resolution.

package cuawindows

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// NativeArchitecture is one architecture supported by the helper payload.
type NativeArchitecture string

// Supported architecture names.
const (
	ArchArm64 NativeArchitecture = "arm64"
	ArchX64   NativeArchitecture = "x64"
)

// NativeHostArchitecture validates the native Windows runtime host from
// Node's platform and architecture names.
func NativeHostArchitecture(platform, architecture string) (NativeArchitecture, error) {
	if platform != "win32" || (architecture != "arm64" && architecture != "x64") {
		return "", errors.New("The Windows Computer Use provider requires Windows on x64 or ARM64")
	}
	return NativeArchitecture(architecture), nil
}

// NativeExecutablePath locates an installed package's helper, using
// Electron's unpacked payload when applicable.
func NativeExecutablePath(packageRoot string, architecture NativeArchitecture) string {
	// TODO (DSH): installed-package paths are placeholders until the Windows
	// package layout is finalized.
	return filepath.Join(unpacked(packageRoot), "native", "bin", "win-"+string(architecture), "dsh-cua-windows.exe")
}

// asarSegment is DSH's `/([\\/])app\.asar(?=[\\/])/u`.
var asarSegment = regexp.MustCompile(`([\\/])app\.asar([\\/])`)

// unpacked maps the first `app.asar` path segment to `app.asar.unpacked`.
func unpacked(root string) string {
	location := asarSegment.FindStringSubmatchIndex(root)
	if location == nil {
		return root
	}
	return root[:location[3]] + "app.asar.unpacked" + root[location[4]:]
}

// checkedExecutable verifies one executable (Node `access(X_OK)`).
func checkedExecutable(executable string, signal context.Context) (string, error) {
	if err := accessExecutable(executable); err != nil {
		return "", err
	}
	if signal != nil && signal.Err() != nil {
		return "", context.Cause(signal)
	}
	return executable, nil
}

// NativeBuildSpec is the package location, architecture and managed
// source-build lifetime.
type NativeBuildSpec struct {
	PackageRoot  string
	Architecture NativeArchitecture
	Subprocess   subprocess.Runtime
	TimeoutMs    float64
	GraceMs      float64
	Signal       context.Context
}

// BuildNativeExecutable publishes the source helper with dotnet from PATH
// under the shared compiler lock.
func BuildNativeExecutable(spec NativeBuildSpec) (string, error) {
	nativeRoot := filepath.Join(spec.PackageRoot, "native")
	runtimeName := "win-" + string(spec.Architecture)
	directory := filepath.Join(nativeRoot, "bin", runtimeName)
	return cua.BuildNativeExecutable(cua.NativeCompilerBuild{
		PackageRoot: spec.PackageRoot, Subprocess: spec.Subprocess, Signal: spec.Signal,
		TimeoutMs: spec.TimeoutMs, GraceMs: spec.GraceMs,
		Argv: []string{"dotnet", "publish", filepath.Join(nativeRoot, "entry", "CuaWindows.csproj"),
			"--configuration", "Release", "--runtime", runtimeName, "--self-contained", "true",
			"--output", directory, "-p:EnableWindowsTargeting=true"},
		LockPath: filepath.Join(nativeRoot, ".build", "compiler"),
		ResolveExecutable: func() (string, error) {
			return checkedExecutable(filepath.Join(directory, "dsh-cua-windows.exe"), spec.Signal)
		},
	})
}

// RootEnv overrides the installation root holding native/bin.
const RootEnv = "ZEOKEEL_CUA_WINDOWS_ROOT"

// PackageRoot resolves the installation root that owns native/bin.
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

// PrepareNativeExecutable builds source helpers on activation; installed
// packages only resolve their payload. Failures never fall back to another
// payload.
func PrepareNativeExecutable(spec NativeBuildSpec) (string, error) {
	if spec.Signal != nil && spec.Signal.Err() != nil {
		return "", context.Cause(spec.Signal)
	}
	source, err := cua.SourceNativePackage(spec.PackageRoot, "packages/experimental/cua-windows")
	if err != nil {
		return "", err
	}
	if source {
		return BuildNativeExecutable(spec)
	}
	return checkedExecutable(NativeExecutablePath(spec.PackageRoot, spec.Architecture), spec.Signal)
}

// HostPlatform is Node's `process.platform`.
func HostPlatform() string {
	if runtime.GOOS == "windows" {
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
