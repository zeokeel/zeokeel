// Port of DSH packages/experimental/environment-ssh/src/index.ts.
//
// SSH transport for the execution environment. Each open starts a stdio
// execution process on the destination through OpenSSH. SSH authenticates the
// channel; host keys are checked strictly against known_hosts, and an unknown
// host key, fetched through ssh so proxy settings apply, is trusted only by a
// pinned fingerprint or a person's confirmation.

package environmentssh

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	environment "github.com/zeokeel/zeokeel/packages/experimental/environment"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "environment-ssh"

// Inject declares the services the transport registers with and starts OpenSSH
// through.
func Inject() []string { return []string{environment.ServiceName, subprocess.ServiceName} }

// Plugin is the Loader row `@deepseek-ai/dsh-environment-ssh`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.PluginInject.
func (*Plugin) Inject() []string { return Inject() }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the configured SSH environment.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	return Apply(ctx, config)
}

// Config is one SSH environment; no model argument selects these values.
type Config struct {
	// Handle is the provider-owned registry key; "" derives it from the SSH
	// destination.
	Handle string `json:"handle"`
	// DisplayName is the user-facing name; "" uses the SSH destination.
	DisplayName string `json:"displayName"`
	// ConfigFile is the OpenSSH configuration file; "" uses the normal
	// OpenSSH search.
	ConfigFile string `json:"configFile"`
	// Host is the OpenSSH destination or `ssh_config` alias.
	Host string `json:"host"`
	// DaemonPath is the absolute daemon destination; "" uses the default on the
	// remote machine.
	DaemonPath string `json:"daemonPath"`
	// Node is the Node executable DSH would run on the destination; unused here
	// (PARITY.md).
	Node string `json:"node"`
	// HostKeys are the `SHA256:` fingerprints trusted without confirmation when
	// the host is not yet in known_hosts.
	HostKeys []string `json:"hostKeys"`
	// KnownHostsFile is the absolute known_hosts file where trusted keys are
	// recorded; "" uses the harness state directory.
	KnownHostsFile string `json:"knownHostsFile"`
	// Ssh is the `ssh` argv prefix; it cannot contain options.
	Ssh []string `json:"ssh"`
	// SshKeygen is the `ssh-keygen` argv prefix.
	SshKeygen []string `json:"sshKeygen"`
	// KillGraceMs is the grace between termination and forced kill of OpenSSH
	// processes.
	KillGraceMs float64 `json:"killGraceMs"`
	// MaxOutputBytes is the retained bytes of OpenSSH standard error and helper
	// output.
	MaxOutputBytes float64 `json:"maxOutputBytes"`
}

// ConfigSchema is the Loader schema, identical to DSH's.
var ConfigSchema = schemastery.Object(
	schemastery.Field("handle", schemastery.String().Min(1)),
	schemastery.Field("displayName", schemastery.String().Min(1)),
	schemastery.Field("configFile", schemastery.String().Min(1)),
	schemastery.Field("host", schemastery.String().Min(1).Pattern(`^[^-]`).Required()),
	schemastery.Field("daemonPath", schemastery.String().Pattern(`^/`)),
	schemastery.Field("node", schemastery.String().Min(1).Default("node")),
	schemastery.Field("hostKeys", schemastery.Array(schemastery.String().Pattern(`^SHA256:`)).Default([]any{})),
	schemastery.Field("knownHostsFile", schemastery.String().Pattern(absolutePathPattern())),
	schemastery.Field("ssh", schemastery.Array(schemastery.String().Min(1).Pattern(`^[^-]`)).Min(1).Default([]any{"ssh"})),
	schemastery.Field("sshKeygen", schemastery.Array(schemastery.String().Min(1).Pattern(`^[^-]`)).Min(1).Default([]any{"ssh-keygen"})),
	schemastery.Field("killGraceMs", schemastery.Natural().Min(1).Max(2147483647).Default(2000)),
	schemastery.Field("maxOutputBytes", schemastery.Natural().Min(1).Default(64*1024)),
)

// absolutePathPattern is DSH's platform-dependent known-hosts path pattern.
func absolutePathPattern() string {
	return `^(?:[a-zA-Z]:[\\/]|\\\\|/)`
}

// Apply registers the configured SSH environment.
func Apply(ctx cordis.Context, config Config) error {
	resolved, err := resolveConfig(config)
	if err != nil {
		return err
	}
	registries, ok := cordis.Get(ctx, environment.Key)
	if !ok || registries == nil {
		return errors.New("environment-ssh: the environments service is unavailable")
	}
	subprocesses, ok := cordis.Get(ctx, subprocess.Key)
	if !ok || subprocesses == nil {
		return errors.New("environment-ssh: the subprocess service is unavailable")
	}
	ssh := append([]string(nil), resolved.Ssh...)
	if resolved.ConfigFile != "" {
		ssh = append(ssh, "-F", expandHome(resolved.ConfigFile))
	}
	handleValue := resolved.Handle
	if handleValue == "" {
		handleValue = "ssh-" + resolved.Host
	}
	displayName := resolved.DisplayName
	if displayName == "" {
		displayName = resolved.Host
	}
	handle, err := registries.Handle(handleValue)
	if err != nil {
		return err
	}
	knownHostsFile := resolved.KnownHostsFile
	if knownHostsFile == "" {
		knownHostsFile = homepaths.DshPath("state", "environment-ssh", "known_hosts")
	}
	cwd := filepath.Dir(knownHostsFile)
	run := CommandRunnerFor(subprocesses, cwd, resolved.KillGraceMs, int64(resolved.MaxOutputBytes))
	session := &sshSession{
		config: resolved, ssh: ToolArgv(ssh), knownHostsFile: knownHostsFile, cwd: cwd,
		run: run, subprocesses: subprocesses,
	}
	transport := environment.TransportFunc(session.open)
	dispose, err := registries.Register(environment.Info{Handle: handle, DisplayName: displayName}, transport)
	if err != nil {
		return err
	}
	// DSH: `ctx.effect(() => ctx.environments.register(info, transport), 'environment-ssh.environment')`.
	_, err = ctx.EffectLabeled("environment-ssh.environment", func() cordis.Effect {
		return cordis.Effect{dispose}
	})
	return err
}

// resolveConfig is DSH's zod parse of the resolved configuration.
func resolveConfig(config Config) (Config, error) {
	if config.Host == "" {
		return Config{}, errors.New("host: Too small: expected string to have >=1 characters")
	}
	if strings.HasPrefix(config.Host, "-") {
		return Config{}, errors.New("host must not start with a dash")
	}
	if config.Handle != "" && len(config.Handle) < 1 {
		return Config{}, errors.New("handle: Too small: expected string to have >=1 characters")
	}
	if config.DisplayName != "" && len(config.DisplayName) < 1 {
		return Config{}, errors.New("displayName: Too small: expected string to have >=1 characters")
	}
	if config.DaemonPath != "" && !strings.HasPrefix(config.DaemonPath, "/") {
		return Config{}, errors.New("daemonPath must be an absolute path on the destination")
	}
	if config.KnownHostsFile != "" && !filepath.IsAbs(config.KnownHostsFile) {
		return Config{}, errors.New("knownHostsFile must be an absolute path")
	}
	if len(config.Ssh) == 0 || len(config.SshKeygen) == 0 {
		return Config{}, errors.New("ssh: expected at least 1 element")
	}
	if len(config.Ssh) > 1 && strings.HasPrefix(config.Ssh[1], "-") {
		return Config{}, errors.New("tool prefixes must not contain options")
	}
	if len(config.SshKeygen) > 1 && strings.HasPrefix(config.SshKeygen[1], "-") {
		return Config{}, errors.New("tool prefixes must not contain options")
	}
	if config.KillGraceMs < 1 || config.MaxOutputBytes < 1 {
		return Config{}, errors.New("killGraceMs: Too small: expected number to be >0")
	}
	return config, nil
}

// sshSession holds one provider instance's resolved configuration.
type sshSession struct {
	config         Config
	ssh            ToolArgv
	knownHostsFile string
	cwd            string
	run            CommandRunner
	subprocesses   subprocess.Runtime
}

// open resolves the destination, establishes trust, installs the daemon and
// connects.
func (s *sshSession) open(open environment.OpenContext) (*environment.Channel, error) {
	if err := os.MkdirAll(s.cwd, 0o700); err != nil {
		return nil, err
	}
	destination, err := ResolveDestination(s.run, s.ssh, s.config.Host, open.Signal)
	if err != nil {
		return nil, err
	}
	if err := s.trust(destination, open); err != nil {
		return nil, err
	}
	knownHostsFiles := append([]string{s.knownHostsFile}, destination.UserKnownHostsFiles...)
	bundle, err := LoadDaemon(daemonArtifactPath())
	if err != nil {
		return nil, err
	}
	daemonPath, err := BootstrapDaemon(func(command string, input []byte) (SshCommandResult, error) {
		args := append(connectionArgs(knownHostsFiles), "--", s.config.Host, command)
		var inputText *string
		if input != nil {
			text := string(input)
			inputText = &text
		}
		return s.run(open.Signal, s.ssh, args, inputText)
	}, BootstrapConfig{Host: s.config.Host, DaemonPath: s.config.DaemonPath}, bundle, open.Signal)
	if err != nil {
		return nil, err
	}
	return s.connect(knownHostsFiles, daemonPath, bundle.Digest, open.Signal)
}

// trust establishes host-key trust for the destination.
func (s *sshSession) trust(destination SshDestination, open environment.OpenContext) error {
	files := []string{s.knownHostsFile}
	files = append(files, destination.UserKnownHostsFiles...)
	files = append(files, destination.GlobalKnownHostsFiles...)
	// A recorded key, matching or not, is left to ssh's strict check: a changed
	// key must fail, never be re-trusted here.
	if known, err := IsKnownHost(s.run, ToolArgv(s.config.SshKeygen), destination.KnownHostsName, files, open.Signal); err != nil {
		return err
	} else if known {
		return nil
	}
	scratch := s.knownHostsFile + ".fetch-" + randomID()
	keys, err := FetchHostKeys(s.run, s.ssh, ToolArgv(s.config.SshKeygen), s.config.Host, destination, scratch, open.Signal)
	if err != nil {
		return err
	}
	var pinned []ScannedKey
	for _, key := range keys {
		for _, fingerprint := range s.config.HostKeys {
			if fingerprint == key.Fingerprint {
				pinned = append(pinned, key)
				break
			}
		}
	}
	if len(pinned) > 0 {
		return RecordHostKeys(s.knownHostsFile, pinned)
	}
	listing := listingOf(keys)
	question := environment.Confirmation{
		Hostname: destination.Hostname,
		Port:     portNumber(destination.Port),
		Keys:     confirmKeys(keys),
		Detail: "Trust the SSH host key of " + destination.KnownHostsName +
			"? Compare with `ssh-keygen -lf` of the host's /etc/ssh/ssh_host_*_key.pub:\n" + listing,
	}
	if open.Confirm != nil {
		agreed, err := open.Confirm(question)
		if err != nil {
			return err
		}
		if agreed {
			return RecordHostKeys(s.knownHostsFile, keys)
		}
	}
	return SshHostKeyUntrustedError("SSH host key of " + destination.KnownHostsName +
		" is not trusted. After verifying it on the host, add its fingerprint to hostKeys:\n" + listing)
}

// RecordHostKeys appends trusted keys to the known-hosts file (DSH `record`).
func RecordHostKeys(file string, keys []ScannedKey) error {
	var builder strings.Builder
	for _, key := range keys {
		builder.WriteString(key.Line)
		builder.WriteString("\n")
	}
	handle, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := handle.WriteString(builder.String()); err != nil {
		_ = handle.Close()
		return err
	}
	return handle.Close()
}

// connectionArgs are the OpenSSH options that enforce strict host-key checking
// against the known-hosts files the transport records into.
func connectionArgs(knownHostsFiles []string) []string {
	quoted := make([]string, len(knownHostsFiles))
	for index, file := range knownHostsFiles {
		quoted[index] = mustOptionQuote(file)
	}
	return []string{"-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
		"-o", "UserKnownHostsFile=" + strings.Join(quoted, " ")}
}

// connect starts the daemon on the destination and returns the channel.
func (s *sshSession) connect(knownHostsFiles []string, daemonPath, digest string, signal context.Context) (*environment.Channel, error) {
	program := s.ssh[0]
	executable, err := s.subprocesses.ResolveExecutable(signal, program, nil)
	if err != nil {
		if cause := context.Cause(signal); cause != nil {
			return nil, cause
		}
		return nil, NewSshEnvironmentError(CodeDependencyMissing,
			"Required local executable "+program+" is unavailable. Install the OpenSSH client or configure its executable path.", err)
	}
	remote := RemoteCommand(RemoteDaemon{DaemonPath: daemonPath, Digest: digest})
	if cause := context.Cause(signal); cause != nil {
		return nil, cause
	}
	argv := append([]string{executable}, s.ssh[1:]...)
	argv = append(argv, connectionArgs(knownHostsFiles)...)
	argv = append(argv, "--", s.config.Host, remote)
	handle, err := s.subprocesses.Spawn(subprocess.SpawnSpec{
		Argv: argv, Cwd: s.cwd, GraceMs: s.config.KillGraceMs, Signal: nil,
		Stdio: subprocess.Stdio{
			Stdin:  subprocess.StdinMode{Kind: subprocess.StdinPipe},
			Stdout: subprocess.Pipe(),
			Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: int64(s.config.MaxOutputBytes)}),
		},
	})
	if err != nil {
		return nil, err
	}
	stdin, stdout := handle.Stdin(), handle.Stdout()
	if stdin == nil || stdout == nil {
		handle.Terminate()
		return nil, errors.New("environment-ssh: the subprocess provider dropped a piped stream")
	}
	ended := environment.NewEndReason()
	go func() {
		ended.Resolve(DescribeEnd(s.config.Host, handle.Done, func() string {
			reader := handle.Collected().Stderr
			if reader == nil {
				return ""
			}
			return reader.ReadFromByte(0).Text
		}))
	}()
	return &environment.Channel{
		Input: stdout, Output: stdin,
		Security: environment.ChannelSecurity{Kind: environment.ChannelSecurityKind},
		Ended:    ended.Ended,
		Close:    func() { handle.Terminate() },
	}, nil
}

// daemonArtifactPath is the local artifact that is uploaded to destinations.
//
// PRODUCT DEVIATION (PARITY.md): no bundled artifact exists, so the deployment
// supplies it. Resolution order: `ZEOKEEL_ENVIRONMENT_DAEMON` (absolute path),
// then `$ZEOKEEL_HOME/bin/environment-daemon`, then `environment-daemon` on
// PATH; an empty result is reported by LoadDaemon as
// ENVIRONMENT_SSH_BOOTSTRAP_FAILED.
func daemonArtifactPath() string {
	if path := os.Getenv("ZEOKEEL_ENVIRONMENT_DAEMON"); path != "" {
		return path
	}
	bundled := filepath.Join(homepaths.DshPath("bin"), "environment-daemon")
	if info, err := os.Stat(bundled); err == nil && !info.IsDir() {
		return bundled
	}
	if found, err := exec.LookPath("environment-daemon"); err == nil {
		return found
	}
	return bundled
}

// listingOf renders key types and fingerprints for a confirmation.
func listingOf(keys []ScannedKey) string {
	lines := make([]string, len(keys))
	for index, key := range keys {
		lines[index] = key.Type + " " + key.Fingerprint
	}
	return strings.Join(lines, "\n")
}

// confirmKeys converts scanned keys to the public confirmation shape.
func confirmKeys(keys []ScannedKey) []environment.HostKey {
	out := make([]environment.HostKey, len(keys))
	for index, key := range keys {
		out[index] = environment.HostKey{Type: key.Type, Fingerprint: key.Fingerprint}
	}
	return out
}

// portNumber parses an OpenSSH port setting.
func portNumber(value string) int {
	var port int
	for index := 0; index < len(value); index++ {
		char := value[index]
		if char < '0' || char > '9' {
			return 22
		}
		port = port*10 + int(char-'0')
	}
	if port == 0 {
		return 22
	}
	return port
}

// randomID is DSH's `randomUUID()` for scratch file names.
func randomID() string {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return fmt.Sprintf("%d", os.Getpid())
	}
	return hex.EncodeToString(buffer)
}
