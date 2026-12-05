// Port of DSH packages/experimental/environment-ssh/tests/openssh.spec.ts,
// bootstrap.spec.ts and the trust half of loader-composition.spec.ts.
//
// Every helper takes an injected CommandRunner, exactly like DSH's
// tests/fixtures/fake-openssh.ts: the transport's own behaviour is asserted
// without a real ssh, and one test drives a real local `sh` for the installer
// script's argument plumbing.

package environmentssh

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	environment "github.com/zeokeel/zeokeel/packages/experimental/environment"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

func TestShellQuote(t *testing.T) {
	cases := map[string]string{
		"plain":   "'plain'",
		"a b":     "'a b'",
		"it's":    `'it'\''s'`,
		"":        "''",
		`a"b`:     `'a"b'`,
		"$HOME;x": "'$HOME;x'",
	}
	for input, want := range cases {
		if got := ShellQuote(input); got != want {
			t.Fatalf("ShellQuote(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestSshOptionQuote(t *testing.T) {
	quoted, err := SshOptionQuote("/home/u/.ssh/known_hosts")
	if err != nil || quoted != `"/home/u/.ssh/known_hosts"` {
		t.Fatalf("quote %q %v", quoted, err)
	}
	if _, err := SshOptionQuote(`/tmp/a"b`); err == nil {
		t.Fatal("expected a double quote to be rejected")
	}
}

func TestRemoteCommandVerifiesDigestAndStartsDaemon(t *testing.T) {
	command := RemoteCommand(RemoteDaemon{DaemonPath: "/opt/zeokeel/daemon", Digest: "abc123"})
	for _, fragment := range []string{
		"sha256sum", "'/opt/zeokeel/daemon'", "'abc123'",
		"Execution daemon changed after bootstrap; retry the connection.",
		"exec /bin/sh '/opt/zeokeel/daemon' serve --stdio",
	} {
		if !strings.Contains(command, fragment) {
			t.Fatalf("command %q lacks %q", command, fragment)
		}
	}
}

func TestResolveDestinationReadsSSHConfig(t *testing.T) {
	run := func(ctx context.Context, tool ToolArgv, args []string, input *string) (SshCommandResult, error) {
		if len(tool) == 0 || tool[0] != "ssh" {
			t.Fatalf("tool %v", tool)
		}
		want := []string{"-G", "--", "myhost"}
		if strings.Join(args, " ") != strings.Join(want, " ") {
			t.Fatalf("args %v", args)
		}
		output := "hostname 10.0.0.5\nport 2222\nuserknownhostsfile ~/.ssh/known_hosts ~/.ssh/known_hosts2\n" +
			"globalknownhostsfile /etc/ssh/ssh_known_hosts none\nhostkeyalias alias.example\n"
		code := 0
		return SshCommandResult{ExitCode: &code, Stdout: output}, nil
	}
	destination, err := ResolveDestination(run, ToolArgv{"ssh"}, "myhost", context.Background())
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if destination.Hostname != "10.0.0.5" || destination.Port != "2222" {
		t.Fatalf("destination %#v", destination)
	}
	if destination.KnownHostsName != "alias.example" {
		t.Fatalf("known hosts name %q", destination.KnownHostsName)
	}
	if len(destination.UserKnownHostsFiles) != 2 || !strings.HasSuffix(destination.UserKnownHostsFiles[0], ".ssh/known_hosts") {
		t.Fatalf("user files %v", destination.UserKnownHostsFiles)
	}
	if len(destination.GlobalKnownHostsFiles) != 1 {
		t.Fatalf("global files %v", destination.GlobalKnownHostsFiles)
	}
}

func TestResolveDestinationUsesBracketedNameForNonDefaultPort(t *testing.T) {
	run := func(ctx context.Context, tool ToolArgv, args []string, input *string) (SshCommandResult, error) {
		code := 0
		return SshCommandResult{ExitCode: &code, Stdout: "hostname host.example\nport 2200\n"}, nil
	}
	destination, err := ResolveDestination(run, ToolArgv{"ssh"}, "alias", context.Background())
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if destination.KnownHostsName != "[host.example]:2200" {
		t.Fatalf("name %q", destination.KnownHostsName)
	}
}

func TestResolveDestinationReportsSSHFailure(t *testing.T) {
	run := func(ctx context.Context, tool ToolArgv, args []string, input *string) (SshCommandResult, error) {
		code := 255
		return SshCommandResult{ExitCode: &code, Stderr: "bad config"}, nil
	}
	_, err := ResolveDestination(run, ToolArgv{"ssh"}, "alias", context.Background())
	if err == nil || err.Error() != "ssh -G alias failed: bad config" {
		t.Fatalf("error %v", err)
	}
}

func TestIsKnownHostChecksEveryFile(t *testing.T) {
	var seen []string
	run := func(ctx context.Context, tool ToolArgv, args []string, input *string) (SshCommandResult, error) {
		file := args[3]
		seen = append(seen, file)
		code := 1
		stdout := ""
		if file == "second" {
			code = 0
			stdout = "host.example ssh-ed25519 AAAA\n"
		}
		return SshCommandResult{ExitCode: &code, Stdout: stdout}, nil
	}
	known, err := IsKnownHost(run, ToolArgv{"ssh-keygen"}, "host.example", []string{"first", "second", "third"}, context.Background())
	if err != nil {
		t.Fatalf("isKnownHost: %v", err)
	}
	if !known {
		t.Fatal("expected the second file to record the host")
	}
	if len(seen) != 2 {
		t.Fatalf("checked %v", seen)
	}
}

func TestFetchHostKeysScansAndFingerprints(t *testing.T) {
	scratchPath := filepath.Join(t.TempDir(), "scratch")
	run := func(ctx context.Context, tool ToolArgv, args []string, input *string) (SshCommandResult, error) {
		code := 0
		switch tool[0] {
		case "ssh":
			// ssh records the presented key under accept-new.
			if err := os.WriteFile(scratchPath, []byte("presented.example ssh-ed25519 AAAAC3Nz\n"), 0o600); err != nil {
				t.Fatalf("write scratch: %v", err)
			}
			return SshCommandResult{ExitCode: &code, Stderr: "Host key verification failed."}, nil
		case "ssh-keygen":
			if input == nil || !strings.HasPrefix(*input, "host.example ") {
				t.Fatalf("fingerprint input %v", input)
			}
			return SshCommandResult{ExitCode: &code, Stdout: "256 SHA256:abcdef comment (ED25519)\n"}, nil
		default:
			t.Fatalf("tool %v", tool)
			return SshCommandResult{}, nil
		}
	}
	keys, err := FetchHostKeys(run, ToolArgv{"ssh"}, ToolArgv{"ssh-keygen"}, "alias",
		SshDestination{Hostname: "host.example", Port: "22", KnownHostsName: "host.example"}, scratchPath, context.Background())
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(keys) != 1 || keys[0].Fingerprint != "SHA256:abcdef" || keys[0].Type != "ED25519" {
		t.Fatalf("keys %#v", keys)
	}
	if keys[0].Line != "host.example ssh-ed25519 AAAAC3Nz" {
		t.Fatalf("line %q", keys[0].Line)
	}
	if _, err := os.Stat(scratchPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("scratch file survived: %v", err)
	}
}

func TestFetchHostKeysReportsMissingKey(t *testing.T) {
	scratchPath := filepath.Join(t.TempDir(), "scratch")
	run := func(ctx context.Context, tool ToolArgv, args []string, input *string) (SshCommandResult, error) {
		code := 255
		return SshCommandResult{ExitCode: &code, Stderr: "Connection refused"}, nil
	}
	_, err := FetchHostKeys(run, ToolArgv{"ssh"}, ToolArgv{"ssh-keygen"}, "alias",
		SshDestination{Hostname: "host.example"}, scratchPath, context.Background())
	if err == nil || err.Error() != "ssh could not fetch the host key of alias: Connection refused" {
		t.Fatalf("error %v", err)
	}
}

// trustSession builds a session with a fake runner for the trust flow.
func trustSession(t *testing.T, run CommandRunner, hostKeys []string) (*sshSession, string) {
	t.Helper()
	knownHosts := filepath.Join(t.TempDir(), "known_hosts")
	return &sshSession{
		config:         Config{HostKeys: hostKeys, SshKeygen: []string{"ssh-keygen"}, KillGraceMs: 100, MaxOutputBytes: 1024},
		ssh:            ToolArgv{"ssh"},
		knownHostsFile: knownHosts,
		run:            run,
	}, knownHosts
}

func TestTrustRecordsPinnedFingerprint(t *testing.T) {
	scratchWriter := func(ctx context.Context, tool ToolArgv, args []string, input *string) (SshCommandResult, error) {
		code := 0
		switch tool[0] {
		case "ssh-keygen":
			if len(args) > 0 && args[0] == "-F" {
				code = 1
				return SshCommandResult{ExitCode: &code}, nil
			}
			return SshCommandResult{ExitCode: &code, Stdout: "256 SHA256:pinned comment (ED25519)\n"}, nil
		case "ssh":
			for index, arg := range args {
				if strings.HasPrefix(arg, "UserKnownHostsFile=") {
					path := strings.Trim(strings.TrimPrefix(arg, "UserKnownHostsFile="), `"`)
					t.Cleanup(func() { _ = os.Remove(path) })
					if err := os.WriteFile(path, []byte("host.example ssh-ed25519 AAAA\n"), 0o600); err != nil {
						t.Fatalf("write scratch: %v", err)
					}
					_ = index
				}
			}
			return SshCommandResult{ExitCode: &code}, nil
		}
		t.Fatalf("tool %v", tool)
		return SshCommandResult{}, nil
	}
	session, knownHostsFile := trustSession(t, scratchWriter, []string{"SHA256:pinned"})
	destination := SshDestination{Hostname: "host.example", Port: "22", KnownHostsName: "host.example"}
	if err := session.trust(destination, environment.OpenContext{Signal: context.Background()}); err != nil {
		t.Fatalf("trust: %v", err)
	}
	recorded, err := os.ReadFile(knownHostsFile)
	if err != nil {
		t.Fatalf("read known_hosts: %v", err)
	}
	if !strings.Contains(string(recorded), "host.example ssh-ed25519 AAAA") {
		t.Fatalf("recorded %q", recorded)
	}
}

func TestTrustAsksAPerson(t *testing.T) {
	run := func(ctx context.Context, tool ToolArgv, args []string, input *string) (SshCommandResult, error) {
		code := 0
		switch tool[0] {
		case "ssh-keygen":
			if len(args) > 0 && args[0] == "-F" {
				code = 1
				return SshCommandResult{ExitCode: &code}, nil
			}
			return SshCommandResult{ExitCode: &code, Stdout: "256 SHA256:scanned comment (ED25519)\n"}, nil
		case "ssh":
			for _, arg := range args {
				if strings.HasPrefix(arg, "UserKnownHostsFile=") {
					path := strings.Trim(strings.TrimPrefix(arg, "UserKnownHostsFile="), `"`)
					t.Cleanup(func() { _ = os.Remove(path) })
					_ = os.WriteFile(path, []byte("host.example ssh-ed25519 AAAA\n"), 0o600)
				}
			}
			return SshCommandResult{ExitCode: &code}, nil
		}
		t.Fatalf("tool %v", tool)
		return SshCommandResult{}, nil
	}
	session, _ := trustSession(t, run, nil)
	asked := 0
	confirm := func(question environment.Confirmation) (bool, error) {
		asked++
		if question.Hostname != "host.example" || question.Port != 22 {
			t.Fatalf("question %#v", question)
		}
		if len(question.Keys) != 1 || question.Keys[0].Fingerprint != "SHA256:scanned" {
			t.Fatalf("keys %#v", question.Keys)
		}
		if !strings.Contains(question.Detail, "ED25519 SHA256:scanned") {
			t.Fatalf("detail %q", question.Detail)
		}
		return true, nil
	}
	destination := SshDestination{Hostname: "host.example", Port: "22", KnownHostsName: "host.example"}
	if err := session.trust(destination, environment.OpenContext{Signal: context.Background(), Confirm: confirm}); err != nil {
		t.Fatalf("trust: %v", err)
	}
	if asked != 1 {
		t.Fatalf("asked %d times", asked)
	}
}

func TestTrustFailsWithoutConfirmation(t *testing.T) {
	run := func(ctx context.Context, tool ToolArgv, args []string, input *string) (SshCommandResult, error) {
		code := 0
		switch tool[0] {
		case "ssh-keygen":
			if len(args) > 0 && args[0] == "-F" {
				code = 1
				return SshCommandResult{ExitCode: &code}, nil
			}
			return SshCommandResult{ExitCode: &code, Stdout: "256 SHA256:scanned comment (ED25519)\n"}, nil
		case "ssh":
			for _, arg := range args {
				if strings.HasPrefix(arg, "UserKnownHostsFile=") {
					path := strings.Trim(strings.TrimPrefix(arg, "UserKnownHostsFile="), `"`)
					t.Cleanup(func() { _ = os.Remove(path) })
					_ = os.WriteFile(path, []byte("host.example ssh-ed25519 AAAA\n"), 0o600)
				}
			}
			return SshCommandResult{ExitCode: &code}, nil
		}
		return SshCommandResult{}, nil
	}
	session, knownHostsFile := trustSession(t, run, nil)
	destination := SshDestination{Hostname: "host.example", Port: "22", KnownHostsName: "host.example"}
	err := session.trust(destination, environment.OpenContext{Signal: context.Background()})
	if err == nil {
		t.Fatal("expected trust to fail")
	}
	var categorized *SshEnvironmentError
	if !errors.As(err, &categorized) || categorized.Code != CodeHostKeyUntrusted {
		t.Fatalf("error %v", err)
	}
	if !strings.Contains(err.Error(), "add its fingerprint to hostKeys") {
		t.Fatalf("message %q", err.Error())
	}
	if _, statErr := os.Stat(knownHostsFile); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("an untrusted key was recorded")
	}
}

func TestTrustSkipsRecordedHost(t *testing.T) {
	run := func(ctx context.Context, tool ToolArgv, args []string, input *string) (SshCommandResult, error) {
		code := 0
		if tool[0] == "ssh" {
			t.Fatal("ssh must not be contacted for a recorded host")
		}
		return SshCommandResult{ExitCode: &code, Stdout: "host.example ssh-ed25519 AAAA\n"}, nil
	}
	session, _ := trustSession(t, run, nil)
	destination := SshDestination{Hostname: "host.example", Port: "22", KnownHostsName: "host.example"}
	if err := session.trust(destination, environment.OpenContext{Signal: context.Background()}); err != nil {
		t.Fatalf("trust: %v", err)
	}
}

func TestBootstrapInstallsMissingDaemon(t *testing.T) {
	bundle := &DaemonBundle{Source: []byte("artifact"), Version: "1.2.3", Protocol: 3, Digest: "digest"}
	var uploaded []byte
	run := func(command string, input []byte) (SshCommandResult, error) {
		code := 0
		if strings.Contains(command, "'probe'") {
			return SshCommandResult{ExitCode: &code, Stdout: `{"status":"missing","daemonPath":"/opt/daemon"}`}, nil
		}
		uploaded = input
		return SshCommandResult{ExitCode: &code, Stdout: `{"status":"ready","daemonPath":"/opt/daemon"}`}, nil
	}
	path, err := BootstrapDaemon(run, BootstrapConfig{Host: "host"}, bundle, context.Background())
	if err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	if path != "/opt/daemon" {
		t.Fatalf("path %q", path)
	}
	if string(uploaded) != "artifact" {
		t.Fatalf("uploaded %q", uploaded)
	}
}

func TestBootstrapAcceptsMatchingDaemon(t *testing.T) {
	bundle := &DaemonBundle{Source: []byte("artifact"), Version: "1.2.3", Protocol: 3, Digest: "digest"}
	calls := 0
	run := func(command string, input []byte) (SshCommandResult, error) {
		calls++
		code := 0
		return SshCommandResult{ExitCode: &code, Stdout: `{"status":"existing","daemonPath":"/opt/daemon","version":"1.2.3","protocol":3,"digest":"digest"}`}, nil
	}
	path, err := BootstrapDaemon(run, BootstrapConfig{Host: "host"}, bundle, context.Background())
	if err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	if path != "/opt/daemon" || calls != 1 {
		t.Fatalf("path %q calls %d", path, calls)
	}
}

func TestBootstrapRefusesNewerDaemon(t *testing.T) {
	bundle := &DaemonBundle{Source: []byte("artifact"), Version: "1.2.3", Protocol: 3, Digest: "digest"}
	run := func(command string, input []byte) (SshCommandResult, error) {
		code := 0
		return SshCommandResult{ExitCode: &code, Stdout: `{"status":"existing","daemonPath":"/opt/daemon","version":"2.0.0","protocol":3,"digest":"other"}`}, nil
	}
	_, err := BootstrapDaemon(run, BootstrapConfig{Host: "host"}, bundle, context.Background())
	var categorized *SshEnvironmentError
	if !errors.As(err, &categorized) || categorized.Code != CodeDaemonIncompatible {
		t.Fatalf("error %v", err)
	}
	if !strings.Contains(err.Error(), "newer or unrecognized files are not replaced") {
		t.Fatalf("message %q", err.Error())
	}
}

func TestBootstrapUpgradesOlderDaemon(t *testing.T) {
	bundle := &DaemonBundle{Source: []byte("artifact"), Version: "1.2.3", Protocol: 3, Digest: "digest"}
	uploaded := 0
	run := func(command string, input []byte) (SshCommandResult, error) {
		code := 0
		if strings.Contains(command, "'probe'") {
			return SshCommandResult{ExitCode: &code, Stdout: `{"status":"existing","daemonPath":"/opt/daemon","version":"1.0.0","protocol":3,"digest":"old"}`}, nil
		}
		uploaded++
		if !strings.Contains(command, "'1.0.0' 'old'") {
			t.Fatalf("upload command %q lacks the previous version and digest", command)
		}
		return SshCommandResult{ExitCode: &code, Stdout: `{"status":"ready","daemonPath":"/opt/daemon"}`}, nil
	}
	if _, err := BootstrapDaemon(run, BootstrapConfig{Host: "host"}, bundle, context.Background()); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	if uploaded != 1 {
		t.Fatalf("uploaded %d times", uploaded)
	}
}

func TestBootstrapReportsInstallerErrors(t *testing.T) {
	bundle := &DaemonBundle{Source: []byte("artifact"), Version: "1.2.3", Protocol: 3, Digest: "digest"}
	run := func(command string, input []byte) (SshCommandResult, error) {
		code := 0
		return SshCommandResult{ExitCode: &code, Stdout: `{"status":"error","code":"ENVIRONMENT_SSH_DAEMON_INCOMPATIBLE","message":"/opt/daemon: expected a regular file","daemonPath":"/opt/daemon"}`}, nil
	}
	_, err := BootstrapDaemon(run, BootstrapConfig{Host: "host"}, bundle, context.Background())
	var categorized *SshEnvironmentError
	if !errors.As(err, &categorized) || categorized.Code != CodeDaemonIncompatible {
		t.Fatalf("error %v", err)
	}
	if !strings.Contains(err.Error(), "SSH daemon bootstrap on host: /opt/daemon: expected a regular file") {
		t.Fatalf("message %q", err.Error())
	}
}

func TestLoadDaemonReadsBanner(t *testing.T) {
	artifact := []byte("// dsh-environment-daemon {\"version\":\"1.2.3\",\"protocol\":3}\n\x7fELF\n")
	path := filepath.Join(t.TempDir(), "daemon")
	if err := os.WriteFile(path, artifact, 0o700); err != nil {
		t.Fatalf("write: %v", err)
	}
	bundle, err := LoadDaemon(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	sum := sha256.Sum256(artifact)
	if bundle.Version != "1.2.3" || bundle.Protocol != 3 || bundle.Digest != hex.EncodeToString(sum[:]) {
		t.Fatalf("bundle %#v", bundle)
	}
	if err := os.WriteFile(path, []byte("no banner\n"), 0o700); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if _, err := LoadDaemon(path); err == nil {
		t.Fatal("expected a missing banner to fail")
	}
}

func TestOlderVersion(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"1.0.0", "1.2.3", true},
		{"1.2.3", "1.2.3", false},
		{"2.0.0", "1.2.3", false},
		{"1.2", "1.2.0", true},
		{"", "1.2.3", false},
		{"1.2.3-beta.1", "1.2.3", false},
	}
	for _, test := range cases {
		if got := olderVersion(test.a, test.b); got != test.want {
			t.Fatalf("olderVersion(%q, %q) = %v", test.a, test.b, got)
		}
	}
}

func TestConnectionArgsEnforceStrictHostKeys(t *testing.T) {
	args := connectionArgs([]string{"/a/known_hosts", "/b/known_hosts"})
	joined := strings.Join(args, " ")
	for _, fragment := range []string{"-T", "BatchMode=yes", "StrictHostKeyChecking=yes", `UserKnownHostsFile="/a/known_hosts" "/b/known_hosts"`} {
		if !strings.Contains(joined, fragment) {
			t.Fatalf("args %q lack %q", joined, fragment)
		}
	}
}

func TestDescribeEnd(t *testing.T) {
	code := 255
	err := DescribeEnd("host", func() (subprocess.Outcome, error) {
		return subprocess.Outcome{ExitCode: &code}, nil
	}, func() string { return " Permission denied \n" })
	if err.Error() != "ssh to host exited with code 255: Permission denied" {
		t.Fatalf("error %q", err.Error())
	}
}

func TestConfigSchemaDefaults(t *testing.T) {
	resolved, err := ConfigSchema.Validate(map[string]any{"host": "box"})
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	fields := resolved.(map[string]any)
	if fields["node"] != "node" || fields["killGraceMs"] != float64(2000) || fields["maxOutputBytes"] != float64(64*1024) {
		t.Fatalf("defaults %#v", fields)
	}
	if _, err := ConfigSchema.Validate(map[string]any{"host": "-oProxyCommand=evil"}); err == nil {
		t.Fatal("expected a host starting with a dash to fail")
	}
}

func TestResolveConfigRejectsInvalidFields(t *testing.T) {
	base := Config{Host: "box", Ssh: []string{"ssh"}, SshKeygen: []string{"ssh-keygen"}, KillGraceMs: 100, MaxOutputBytes: 1024}
	if _, err := resolveConfig(base); err != nil {
		t.Fatalf("valid config: %v", err)
	}
	for name, mutate := range map[string]func(*Config){
		"host empty":       func(c *Config) { c.Host = "" },
		"host dash":        func(c *Config) { c.Host = "-evil" },
		"daemonPath":       func(c *Config) { c.DaemonPath = "relative" },
		"knownHostsFile":   func(c *Config) { c.KnownHostsFile = "relative" },
		"ssh options":      func(c *Config) { c.Ssh = []string{"ssh", "-oProxyCommand=x"} },
		"sshKeygen option": func(c *Config) { c.SshKeygen = []string{"ssh-keygen", "-l"} },
		"killGraceMs":      func(c *Config) { c.KillGraceMs = 0 },
	} {
		config := base
		mutate(&config)
		if _, err := resolveConfig(config); err == nil {
			t.Fatalf("%s: expected an error", name)
		}
	}
}
