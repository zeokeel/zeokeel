// Port of the artifact half of DSH packages/experimental/environment-ssh/tests/bootstrap.spec.ts:
// the metadata banner, the digest and the self-extracting stub the Go artifact
// needs (PARITY.md).

package environmentssh

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	environment "github.com/zeokeel/zeokeel/packages/experimental/environment"
)

func TestBuildStubPutsTheBannerOnTheSecondLine(t *testing.T) {
	artifact, err := BuildStub(StubOptions{Payload: []byte("\x7fELF payload"), Version: "1.2.3"})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	lines := strings.SplitN(string(artifact), "\n", 4)
	if lines[0] != "#!/bin/sh" {
		t.Fatalf("first line %q", lines[0])
	}
	if lines[1] != `# dsh-environment-daemon {"version":"1.2.3","protocol":3}` {
		t.Fatalf("banner %q", lines[1])
	}
	if !bytes.HasSuffix(artifact, []byte("\x7fELF payload")) {
		t.Fatal("the payload is not appended verbatim")
	}
	metadata, err := ArtifactMetadataOf(artifact)
	if err != nil {
		t.Fatalf("metadata: %v", err)
	}
	if metadata.Version != "1.2.3" || metadata.Protocol != environment.ProtocolVersion {
		t.Fatalf("metadata %#v", metadata)
	}
}

func TestBuildStubOffsetPointsAtThePayload(t *testing.T) {
	payload := []byte("PAYLOAD-BYTES")
	artifact, err := BuildStub(StubOptions{Payload: payload, Version: "1.2.3"})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	offset, err := stubOffsetFor(artifact)
	if err != nil {
		t.Fatalf("offset: %v", err)
	}
	if got := string(artifact[offset-1:]); got != string(payload) {
		t.Fatalf("bytes at offset %d are %q", offset, got)
	}
}

func TestArtifactMetadataAcceptsBothBannerForms(t *testing.T) {
	jsArtifact := []byte("// dsh-environment-daemon {\"version\":\"9.9.9\",\"protocol\":3}\nimport x from 'y'\n")
	metadata, err := ArtifactMetadataOf(jsArtifact)
	if err != nil || metadata.Version != "9.9.9" {
		t.Fatalf("DSH form: %#v %v", metadata, err)
	}
	for _, invalid := range [][]byte{
		[]byte("#!/bin/sh\n"),
		[]byte("# dsh-environment-daemon not json\n"),
		[]byte("# dsh-environment-daemon {\"version\":\"\",\"protocol\":3}\n"),
		[]byte("# dsh-environment-daemon {\"version\":\"1.0.0\"}\n"),
		[]byte("\n\n# dsh-environment-daemon {\"version\":\"1.0.0\",\"protocol\":3}\n"),
	} {
		if _, err := ArtifactMetadataOf(invalid); err == nil {
			t.Fatalf("expected %q to fail", invalid)
		}
	}
}

func TestStubExtractsAndRunsItsPayload(t *testing.T) {
	dir := t.TempDir()
	// A shell payload stands in for the ELF: the stub only copies and execs.
	payload := []byte("#!/bin/sh\necho \"payload says $1\"\n")
	payloadPath := filepath.Join(dir, "payload")
	if err := os.WriteFile(payloadPath, payload, 0o700); err != nil {
		t.Fatalf("write payload: %v", err)
	}
	artifact, err := BuildStub(StubOptions{Payload: payload, Version: "1.2.3"})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	artifactPath := filepath.Join(dir, "artifact")
	if err := os.WriteFile(artifactPath, artifact, 0o700); err != nil {
		t.Fatalf("write artifact: %v", err)
	}
	command := exec.Command("/bin/sh", artifactPath, "hello")
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		t.Fatalf("run stub: %v (%s)", err, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "payload says hello" {
		t.Fatalf("output %q", got)
	}
	// The extracted payload is a sibling of the stub, so a second start is a
	// plain exec.
	if _, err := os.Stat(filepath.Join(dir, ".dsh-environment-daemon")); err != nil {
		t.Fatalf("extracted payload: %v", err)
	}
}

func TestBuildStubRequiresAPayload(t *testing.T) {
	if _, err := BuildStub(StubOptions{}); err == nil {
		t.Fatal("expected an empty payload to fail")
	}
}

func TestBuildArtifactFromFile(t *testing.T) {
	dir := t.TempDir()
	payloadPath := filepath.Join(dir, "payload")
	if err := os.WriteFile(payloadPath, []byte("payload"), 0o700); err != nil {
		t.Fatalf("write payload: %v", err)
	}
	output := filepath.Join(dir, "out", "environment-daemon")
	if err := BuildArtifactFromFile(payloadPath, output, StubOptions{Version: "2.0.0"}); err != nil {
		t.Fatalf("build artifact: %v", err)
	}
	info, err := os.Stat(output)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("mode %v", info.Mode())
	}
	bundle, err := LoadDaemon(output)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if bundle.Version != "2.0.0" {
		t.Fatalf("bundle %#v", bundle)
	}
	sum := sha256.Sum256(mustRead(t, output))
	if bundle.Digest != hex.EncodeToString(sum[:]) {
		t.Fatalf("digest %q", bundle.Digest)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}
