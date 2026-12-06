// Go-only artifact format for the SSH transport: the self-extracting shell stub
// that the bootstrap uploads to a destination.
//
// DSH publishes a single Node ESM file (`daemon.js`) whose first line is a
// comment carrying the artifact metadata:
//
//	// dsh-environment-daemon {"version":"…","protocol":3,"node":"^24 || ^26"}
//
// `bootstrap.ts` reads that line as bytes, hashes the file and installs it
// atomically, and the transport then starts it with `node`. A Go artifact is a
// native executable, which cannot carry a leading comment line and still be
// executed by the kernel, so the published artifact is a POSIX shell stub:
//
//	#!/bin/sh
//	# dsh-environment-daemon {"version":"…","protocol":3}
//	<extract-and-exec script>
//	<the ELF payload, appended verbatim>
//
// The stub extracts the payload next to itself on first use (so a start costs
// one `tail -c` copy), then execs it with its own arguments. Everything the
// bootstrap protocol asserts — the metadata banner, the SHA-256 digest, the
// atomic publish, the installation lock, the version comparison and every
// failure code and message — is unchanged; only `inspect()` additionally
// accepts the banner on the second line with a `#` comment prefix (PARITY.md).
//
// The payload offset is written into the script as a fixed-width field; because
// the field's digits are part of the script, BuildStub iterates until the
// offset it embeds is the offset the stub actually has.

package environmentssh

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	environment "github.com/zeokeel/zeokeel/packages/experimental/environment"
)

// ArtifactVersion is the version the stub banner reports. The build injects it
// (`-ldflags "-X github.com/zeokeel/zeokeel/packages/experimental/environment-ssh.ArtifactVersion=<version>"`)
// so the banner, the package version and PARITY.md have one source of truth.
var ArtifactVersion = "0.0.0-dev"

// artifactBannerPrefix is DSH's metadata prefix, for both the `//` comment of
// the published JS file and the `#` comment of the Go stub.
const artifactBannerPrefix = "dsh-environment-daemon "

// ArtifactMetadata is the banner's payload, as `bootstrap.ts` defines it.
type ArtifactMetadata struct {
	// Version is the exact package version.
	Version string `json:"version"`
	// Protocol is the wire protocol version.
	Protocol int `json:"protocol"`
}

// StubOptions are the inputs of one artifact build.
type StubOptions struct {
	// Payload is the daemon executable's bytes (the value of the built
	// `apps/environment-daemon`).
	Payload []byte
	// Version is the banner's version; "" uses ArtifactVersion.
	Version string
	// Protocol is the banner's wire protocol version; 0 uses the environment
	// package's ProtocolVersion.
	Protocol int
	// Name is the payload file name the stub writes next to itself; "" uses
	// ".dsh-environment-daemon".
	Name string
}

// BuildStub renders the self-extracting artifact the bootstrap installs.
func BuildStub(options StubOptions) ([]byte, error) {
	if len(options.Payload) == 0 {
		return nil, errors.New("environment-ssh: the artifact stub needs a non-empty payload")
	}
	version := options.Version
	if version == "" {
		version = ArtifactVersion
	}
	protocol := options.Protocol
	if protocol == 0 {
		protocol = environment.ProtocolVersion
	}
	name := options.Name
	if name == "" {
		name = ".dsh-environment-daemon"
	}
	banner, err := json.Marshal(ArtifactMetadata{Version: version, Protocol: protocol})
	if err != nil {
		return nil, err
	}
	script := stubScript(string(banner), name)
	// The offset is the first byte after the script; the field is fixed width,
	// so two passes settle it.
	offset := fmt.Sprintf("%012d", len(script)+1)
	for attempt := 0; attempt < 4; attempt++ {
		candidate := strings.Replace(script, stubOffsetPlaceholder, offset, 1)
		want := fmt.Sprintf("%012d", len(candidate)+1)
		if want == offset {
			return append([]byte(candidate), options.Payload...), nil
		}
		offset = want
	}
	return nil, errors.New("environment-ssh: the artifact stub offset did not settle")
}

// stubOffsetPlaceholder is the fixed-width field the real offset replaces.
const stubOffsetPlaceholder = "@@OFFSET@@"

// stubScript is the stub body before the offset is filled in.
func stubScript(banner, payloadName string) string {
	return `#!/bin/sh
# ` + artifactBannerPrefix + banner + `
set -e
self=$0
dir=$(dirname "$self")
payload="$dir"/` + shellWord(payloadName) + `
offset=` + stubOffsetPlaceholder + `
if [ ! -x "$payload" ]; then
  temporary="$payload.$$"
  tail -c +"$offset" "$self" > "$temporary"
  chmod 700 "$temporary"
  mv "$temporary" "$payload"
fi
exec "$payload" "$@"
`
}

// shellWord renders a file name for the stub's own use (no quoting surprises).
func shellWord(word string) string {
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// ArtifactMetadataOf reads the metadata banner out of an artifact's leading
// bytes. DSH accepts only the first line; the Go stub is a `#!/bin/sh` script,
// so the banner may also be the second line (PARITY.md).
func ArtifactMetadataOf(head []byte) (ArtifactMetadata, error) {
	text := string(head)
	lines := strings.SplitN(text, "\n", 3)
	for index := 0; index < len(lines) && index < 2; index++ {
		line := strings.TrimSuffix(lines[index], "\r")
		for _, prefix := range []string{"// ", "# "} {
			if !strings.HasPrefix(line, prefix) {
				continue
			}
			rest := line[len(prefix):]
			if !strings.HasPrefix(rest, artifactBannerPrefix) {
				continue
			}
			var metadata ArtifactMetadata
			if err := json.Unmarshal([]byte(rest[len(artifactBannerPrefix):]), &metadata); err != nil {
				return ArtifactMetadata{}, fmt.Errorf("invalid daemon metadata JSON: %w", err)
			}
			if metadata.Version == "" || metadata.Protocol <= 0 {
				return ArtifactMetadata{}, errors.New("invalid daemon metadata fields")
			}
			return metadata, nil
		}
	}
	return ArtifactMetadata{}, errors.New("missing or oversized daemon metadata banner")
}

// BuildArtifactFromFile reads one payload executable, wraps it in the stub and
// writes the artifact. It is the function a build step calls, and it keeps the
// metadata and the payload's bytes together.
func BuildArtifactFromFile(payloadPath, outputPath string, options StubOptions) error {
	payload, err := os.ReadFile(payloadPath)
	if err != nil {
		return err
	}
	options.Payload = payload
	artifact, err := BuildStub(options)
	if err != nil {
		return err
	}
	if directory := filepath.Dir(outputPath); directory != "" {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			return err
		}
	}
	if err := os.WriteFile(outputPath, artifact, 0o700); err != nil {
		return err
	}
	// DSH writes the artifact once with its mode and stops there. A second
	// chmod is a failure point after the file is already complete, and on
	// Windows it cannot express "executable" at all (the flag is not POSIX).
	return nil
}

// artifactHeadBytes is how many leading bytes the installer reads for the
// banner, as DSH's 4096-byte window.
const artifactHeadBytes = 4096

// artifactMetadataOfFile reads the banner of an artifact on disk.
func artifactMetadataOfFile(path string) (ArtifactMetadata, error) {
	handle, err := os.Open(path)
	if err != nil {
		return ArtifactMetadata{}, err
	}
	defer func() { _ = handle.Close() }()
	head := make([]byte, artifactHeadBytes)
	count, err := handle.Read(head)
	if err != nil && count == 0 {
		return ArtifactMetadata{}, err
	}
	// Only the first two lines matter; a missing newline within the window is
	// still a banner.
	return ArtifactMetadataOf(head[:count])
}

// stubOffsetFor is the byte offset the stub extracts from, used by tests.
func stubOffsetFor(artifact []byte) (int, error) {
	text := string(artifact)
	marker := "offset="
	index := strings.Index(text, marker)
	if index < 0 {
		return 0, errors.New("artifact stub has no offset field")
	}
	rest := text[index+len(marker):]
	end := strings.Index(rest, "\n")
	if end < 0 {
		return 0, errors.New("artifact stub has no offset line")
	}
	value, err := strconv.Atoi(rest[:end])
	if err != nil {
		return 0, err
	}
	if value < 1 || value > len(artifact) {
		return 0, fmt.Errorf("artifact stub offset %d is outside the artifact", value)
	}
	return value, nil
}

// trimBannerLines is a small helper for diagnostics: the artifact's first two
// lines.
func trimBannerLines(artifact []byte) string {
	lines := bytes.SplitN(artifact, []byte("\n"), 3)
	var builder strings.Builder
	for index := 0; index < len(lines) && index < 2; index++ {
		builder.Write(lines[index])
		builder.WriteString("\n")
	}
	return builder.String()
}
