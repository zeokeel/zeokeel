// Port of DSH packages/experimental/environment-ssh/src/bootstrap.ts.
//
// Validates and atomically installs the bundled execution daemon on an SSH
// destination.
//
// DSH's artifact is a Node ESM bundle (`daemon.js`) carrying a first-line
// metadata banner, and its remote installer is a Node script run with
// `node -e`. Go has no Node artifact (PARITY.md), so the artifact is a native
// executable that this repository's hidden `environment-daemon` subcommand
// builds, and the remote installer is a POSIX shell script: same phases, same
// lock, same atomic rename, same SHA-256 verification, same failure codes.

package environmentssh

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// DaemonBundle is the installed daemon artifact and the metadata required for
// remote verification.
type DaemonBundle struct {
	// Source is the complete artifact bytes, including its first-line banner.
	Source []byte
	// Version is the exact package version.
	Version string
	// Protocol is the wire protocol version.
	Protocol int
	// Digest is the lowercase SHA-256 digest of the complete artifact.
	Digest string
}

// DefaultDaemonPath is the destination path DSH defaults to for the artifact.
// PRODUCT DEVIATION (PARITY.md): the data directory is ZeoKeel's.
const DefaultDaemonPath = ".cache/zeokeel/environment/daemon"

// LoadDaemon reads the daemon artifact without executing it and validates its
// banner.
func LoadDaemon(path string) (*DaemonBundle, error) {
	source, err := os.ReadFile(path)
	if err != nil {
		return nil, NewSshEnvironmentError(CodeBootstrapFailed,
			"Cannot read the installed environment daemon artifact. Reinstall the matching Harness package.", err)
	}
	head := source
	if len(head) > artifactHeadBytes {
		head = head[:artifactHeadBytes]
	}
	metadata, err := ArtifactMetadataOf(head)
	if err != nil {
		return nil, NewSshEnvironmentError(CodeBootstrapFailed,
			"Cannot read the installed environment daemon artifact. Reinstall the matching Harness package.", err)
	}
	sum := sha256.Sum256(source)
	return &DaemonBundle{Source: source, Version: metadata.Version, Protocol: metadata.Protocol, Digest: hex.EncodeToString(sum[:])}, nil
}

// bootstrapResponse is one installer answer.
type bootstrapResponse struct {
	Status     string `json:"status"`
	DaemonPath string `json:"daemonPath"`
	Version    string `json:"version"`
	Protocol   int    `json:"protocol"`
	Digest     string `json:"digest"`
	Code       string `json:"code"`
	Message    string `json:"message"`
}

// remoteScript is the POSIX shell installer. It receives
// `mode daemonPath version protocol digest previousVersion previousDigest` as
// arguments (an empty string means absent) and prints one JSON line. The
// artifact bytes arrive on standard input in upload mode.
//
// The metadata banner is DSH's `// dsh-environment-daemon {…}` comment; a Go
// stub is a `#!/bin/sh` script, so the banner may sit on the second line under a
// `#` comment (PARITY.md). Every other rule is DSH's: regular file without a
// symlink, banner present, version and protocol fields readable, digest match,
// atomic publish behind a lock directory, no replacement of equal-or-newer
// files.
const remoteScript = `
set -u
mode=$1; daemonPath=$2; version=$3; protocol=$4; digest=$5; previousVersion=$6; previousDigest=$7
emit() { printf '%s\n' "$1"; }
failed() { emit "{\"status\":\"error\",\"code\":\"$1\",\"message\":\"$2\",\"daemonPath\":\"$daemonPath\"}"; exit 0; }
[ -n "$daemonPath" ] || daemonPath="$HOME/.cache/zeokeel/environment/daemon"
digestOf() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1
  else shasum -a 256 "$1" | cut -d' ' -f1; fi
}
bannerOf() {
  head4096=$(head -c 4096 "$daemonPath")
  line1=$(printf '%s\n' "$head4096" | head -n 1)
  line2=$(printf '%s\n' "$head4096" | head -n 2 | tail -n 1)
  banner=""
  for candidate in "$line1" "$line2"; do
    case "$candidate" in
      "// dsh-environment-daemon "*|"# dsh-environment-daemon "*) banner="$candidate"; break;;
    esac
  done
  [ -n "$banner" ] || return 1
  if [ "${banner#// }" != "$banner" ]; then banner=${banner#// }; else banner=${banner#\# }; fi
  printf '%s' "${banner#dsh-environment-daemon }"
}
setmeta() {
  banner=$(bannerOf) || failed ENVIRONMENT_SSH_DAEMON_INCOMPATIBLE "$daemonPath: unrecognized daemon metadata banner. Choose an absent daemon path or remove the incompatible file after inspection."
  currentVersion=$(printf '%s' "$banner" | sed -n 's/.*"version":"\([^"]*\)".*/\1/p')
  currentProtocol=$(printf '%s' "$banner" | sed -n 's/.*"protocol":\([0-9][0-9]*\).*/\1/p')
  [ -n "$currentVersion" ] && [ -n "$currentProtocol" ] || failed ENVIRONMENT_SSH_DAEMON_INCOMPATIBLE "$daemonPath: invalid daemon metadata fields. Choose an absent daemon path or remove the incompatible file after inspection."
  currentDigest=$(digestOf "$daemonPath")
}
same() { [ "$1" = "$version" ] && [ "$2" = "$protocol" ] && [ "$3" = "$digest" ]; }
if [ -e "$daemonPath" ] || [ -L "$daemonPath" ]; then
  if [ -L "$daemonPath" ] || [ ! -f "$daemonPath" ]; then
    failed ENVIRONMENT_SSH_DAEMON_INCOMPATIBLE "$daemonPath: expected a regular file without a symlink. Choose an absent daemon path or remove the incompatible file after inspection."
  fi
  setmeta
  if [ "$mode" = "probe" ]; then
    emit "{\"status\":\"existing\",\"daemonPath\":\"$daemonPath\",\"version\":\"$currentVersion\",\"protocol\":$currentProtocol,\"digest\":\"$currentDigest\"}"
    exit 0
  fi
fi
if [ "$mode" = "probe" ]; then
  emit "{\"status\":\"missing\",\"daemonPath\":\"$daemonPath\"}"
  exit 0
fi
temporary="$daemonPath.upload-$$"
lock="$daemonPath.install-lock"
mkdir -p "$(dirname "$daemonPath")" 2>/dev/null || failed ENVIRONMENT_SSH_BOOTSTRAP_FAILED "$daemonPath: cannot create the containing directory."
cat > "$temporary" || failed ENVIRONMENT_SSH_BOOTSTRAP_FAILED "$daemonPath: cannot write the upload."
chmod 600 "$temporary" 2>/dev/null
actual=$(digestOf "$temporary")
if [ "$actual" != "$digest" ]; then
  rm -f "$temporary"
  failed ENVIRONMENT_SSH_BOOTSTRAP_FAILED "Upload SHA-256 mismatch: expected $digest, found $actual"
fi
if mkdir "$lock" 2>/dev/null; then locked=1; else
  locked=0
  currentVersion=""; currentProtocol=""; currentDigest=""
  if [ -f "$daemonPath" ]; then setmeta; fi
  if ! same "$currentVersion" "$currentProtocol" "$currentDigest"; then
    rm -f "$temporary"
    failed ENVIRONMENT_SSH_BOOTSTRAP_FAILED "Daemon installation is busy at $lock. Retry after the installer finishes; inspect a leftover lock before removing it."
  fi
fi
if [ "$locked" = "1" ]; then
  if [ ! -e "$daemonPath" ]; then
    ln "$temporary" "$daemonPath" 2>/dev/null || cp "$temporary" "$daemonPath" || { rmdir "$lock" 2>/dev/null; rm -f "$temporary"; failed ENVIRONMENT_SSH_BOOTSTRAP_FAILED "$daemonPath: cannot publish the daemon."; }
  else
    setmeta
    if same "$currentVersion" "$currentProtocol" "$currentDigest"; then :; elif [ "$currentVersion" = "$previousVersion" ] && [ "$currentDigest" = "$previousDigest" ]; then
      mv "$temporary" "$daemonPath" || { rmdir "$lock" 2>/dev/null; failed ENVIRONMENT_SSH_BOOTSTRAP_FAILED "$daemonPath: cannot replace the daemon."; }
    else
      rmdir "$lock" 2>/dev/null
      rm -f "$temporary"
      failed ENVIRONMENT_SSH_DAEMON_INCOMPATIBLE "$daemonPath: daemon changed during installation; retry to check its version. Choose an absent daemon path or remove the incompatible file after inspection."
    fi
  fi
  chmod 700 "$daemonPath" 2>/dev/null
  publishedDigest=$(digestOf "$daemonPath")
  rmdir "$lock" 2>/dev/null
  rm -f "$temporary"
  if [ "$publishedDigest" != "$digest" ]; then
    failed ENVIRONMENT_SSH_DAEMON_INCOMPATIBLE "$daemonPath: published daemon does not match the requested version and digest. Choose an absent daemon path or remove the incompatible file after inspection."
  fi
fi
rm -f "$temporary"
emit "{\"status\":\"ready\",\"daemonPath\":\"$daemonPath\"}"
`

// BootstrapRun runs one remote installer phase. An empty input leaves standard
// input unused.
type BootstrapRun func(command string, input []byte) (SshCommandResult, error)

// BootstrapConfig is the destination and the optional absolute daemon path.
type BootstrapConfig struct {
	Host       string
	DaemonPath string
}

// BootstrapDaemon resolves the remote daemon path, installs a missing daemon or
// atomically upgrades a lower version. Matching releases must have the expected
// protocol and digest; newer and unrecognized files fail unchanged. A
// publication lock prevents concurrent installers from downgrading a newer
// release.
func BootstrapDaemon(run BootstrapRun, config BootstrapConfig, bundle *DaemonBundle, signal context.Context) (string, error) {
	daemonPath := config.DaemonPath
	phase := func(mode string, previous *bootstrapResponse) (*bootstrapResponse, error) {
		if cause := context.Cause(signal); cause != nil {
			return nil, cause
		}
		previousVersion, previousDigest := "", ""
		if previous != nil {
			previousVersion, previousDigest = previous.Version, previous.Digest
		}
		// One shell word per field: the script reads them as `$1`...`$7`
		// (`sh -c script name arg...`), and an empty word means "absent".
		words := []string{"sh", "-c", ShellQuote(remoteScript), "environment-daemon"}
		for _, field := range []string{
			mode, daemonPath, bundle.Version, strconv.Itoa(bundle.Protocol), bundle.Digest, previousVersion, previousDigest,
		} {
			words = append(words, ShellQuote(field))
		}
		command := strings.Join(words, " ")
		var input []byte
		if mode == "upload" {
			input = bundle.Source
		}
		result, err := run(command, input)
		if err != nil {
			if cause := context.Cause(signal); cause != nil {
				return nil, cause
			}
			return nil, NewSshEnvironmentError(CodeBootstrapFailed,
				fmt.Sprintf("SSH daemon bootstrap on %s failed. Check the SSH connection and destination permissions.", config.Host), err)
		}
		if cause := context.Cause(signal); cause != nil {
			return nil, cause
		}
		if result.ExitCode == nil || *result.ExitCode != 0 {
			code := "null"
			if result.ExitCode != nil {
				code = strconv.Itoa(*result.ExitCode)
			}
			return nil, NewSshEnvironmentError(CodeBootstrapFailed,
				fmt.Sprintf("Invalid daemon bootstrap response from %s: SSH exited with code %s: %s. Check the SSH connection and remote destination.", config.Host, code, result.Stderr), nil)
		}
		var response bootstrapResponse
		if err := json.Unmarshal([]byte(strings.TrimSpace(result.Stdout)), &response); err != nil {
			return nil, NewSshEnvironmentError(CodeBootstrapFailed,
				fmt.Sprintf("Invalid daemon bootstrap response from %s: %s. Check the SSH connection and remote destination.", config.Host, err.Error()), err)
		}
		if response.Status == "error" {
			code := response.Code
			if code == "" {
				code = CodeBootstrapFailed
			}
			return nil, NewSshEnvironmentError(code,
				fmt.Sprintf("SSH daemon bootstrap on %s: %s", config.Host, response.Message), nil)
		}
		if response.DaemonPath != "" {
			daemonPath = response.DaemonPath
		}
		return &response, nil
	}
	current, err := phase("probe", nil)
	if err != nil {
		return "", err
	}
	if current.Status == "existing" {
		if current.Version == bundle.Version && current.Protocol == bundle.Protocol && current.Digest == bundle.Digest {
			return current.DaemonPath, nil
		}
		if !olderVersion(current.Version, bundle.Version) {
			return "", NewSshEnvironmentError(CodeDaemonIncompatible,
				fmt.Sprintf("Daemon on %s at %s: expected version %s protocol %d, found version %s protocol %d. Equal versions must match the bundle digest; newer or unrecognized files are not replaced.",
					config.Host, current.DaemonPath, bundle.Version, bundle.Protocol, current.Version, current.Protocol), nil)
		}
	}
	installed, err := phase("upload", current)
	if err != nil {
		return "", err
	}
	if installed.Status != "ready" {
		return "", NewSshEnvironmentError(CodeBootstrapFailed,
			fmt.Sprintf("Daemon upload to %s did not publish the daemon.", config.Host), nil)
	}
	return installed.DaemonPath, nil
}

// olderVersion reports whether version a is a valid dotted version lower than
// b (DSH `semver.valid(a) !== null && semver.lt(a, b)`, restricted to the
// numeric components this artifact versioning uses).
func olderVersion(a, b string) bool {
	parse := func(value string) ([]int, bool) {
		if value == "" {
			return nil, false
		}
		parts := strings.Split(strings.TrimPrefix(value, "v"), ".")
		out := make([]int, 0, len(parts))
		for _, part := range parts {
			dash := strings.IndexAny(part, "-+")
			if dash >= 0 {
				part = part[:dash]
			}
			number, err := strconv.Atoi(part)
			if err != nil {
				return nil, false
			}
			out = append(out, number)
		}
		return out, len(out) > 0
	}
	left, okLeft := parse(a)
	right, okRight := parse(b)
	if !okLeft || !okRight {
		return false
	}
	for index := 0; index < len(left) && index < len(right); index++ {
		if left[index] != right[index] {
			return left[index] < right[index]
		}
	}
	return len(left) < len(right)
}

// DaemonPathDir is the directory that holds the destination artifact, used as
// the working directory of the OpenSSH helper commands.
func DaemonPathDir(path string) string {
	if path == "" {
		return ""
	}
	return filepath.Dir(expandHome(path))
}
