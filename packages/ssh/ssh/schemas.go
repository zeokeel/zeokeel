// Port of DSH packages/ssh/ssh/src/schemas.ts.
//
// Strict JSON validation for SSH helper requests and remote observations.
// Each zod schema the client or helper consumes is a Parse* function over
// the raw JSON value; unknown keys are rejected as zod `.strict()` does.

package ssh

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fspatch "github.com/zeokeel/zeokeel/packages/fs/fs-patch"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
)

// SshProcessId is the identity of one prepared or running process in its
// owning SSH helper.
type SshProcessId string

// SshTextStreamId is the identity of one open text iterator in its owning
// SSH helper.
type SshTextStreamId string

// MAX_BYTE_WRITE_BYTES is the largest byte write one `fs.writeBytes` request
// accepts, before base64 encoding.
const MAX_BYTE_WRITE_BYTES = 8 * 1024 * 1024

// ValidationError is a schema rejection (DSH ZodError).
type ValidationError struct{ Message string }

func (e *ValidationError) Error() string { return e.Message }

// ErrorName reports the DSH error name.
func (e *ValidationError) ErrorName() string { return "ZodError" }

func invalid(format string, args ...any) error {
	return &ValidationError{Message: fmt.Sprintf(format, args...)}
}

// zod's z.uuid(): RFC 9562 variants plus the nil and max UUIDs.
var uuidPattern = regexp.MustCompile(`^([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-8][0-9a-fA-F]{3}-[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}|00000000-0000-0000-0000-000000000000|ffffffff-ffff-ffff-ffff-ffffffffffff)$`)

var hex64Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ParseProcessID admits a process identity from the private helper protocol.
func ParseProcessID(value string) (SshProcessId, error) {
	if !uuidPattern.MatchString(value) {
		return "", invalid("Invalid UUID")
	}
	return SshProcessId(value), nil
}

// ParseTextStreamID admits a text iterator identity from the private helper protocol.
func ParseTextStreamID(value string) (SshTextStreamId, error) {
	if !uuidPattern.MatchString(value) {
		return "", invalid("Invalid UUID")
	}
	return SshTextStreamId(value), nil
}

// IsRemotePath is DSH `remotePath`: a remote POSIX absolute path; spelling is
// preserved until remote canonicalization.
func IsRemotePath(value string) bool {
	return value != "" && strings.HasPrefix(value, "/") && !strings.Contains(value, "\x00")
}

// object decodes a strict JSON object: every key must be in allowed.
func object(raw json.RawMessage, allowed ...string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, invalid("Invalid input: expected object")
	}
	for key := range fields {
		if !containsString(allowed, key) {
			return nil, invalid("Unrecognized key: %q", key)
		}
	}
	return fields, nil
}

func isNull(raw json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(raw), []byte("null")) }

func stringField(fields map[string]json.RawMessage, key string, optional bool) (string, bool, error) {
	raw, ok := fields[key]
	if !ok {
		if optional {
			return "", false, nil
		}
		return "", false, invalid("Invalid input: expected string at %s", key)
	}
	var value string
	if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &value) != nil {
		return "", false, invalid("Invalid input: expected string at %s", key)
	}
	return value, true, nil
}

func numberField(fields map[string]json.RawMessage, key string, optional bool) (float64, bool, error) {
	raw, ok := fields[key]
	if !ok {
		if optional {
			return 0, false, nil
		}
		return 0, false, invalid("Invalid input: expected number at %s", key)
	}
	var value float64
	if isNull(raw) || json.Unmarshal(raw, &value) != nil {
		return 0, false, invalid("Invalid input: expected number at %s", key)
	}
	return value, true, nil
}

func intField(fields map[string]json.RawMessage, key string, optional bool) (int64, bool, error) {
	value, ok, err := numberField(fields, key, optional)
	if err != nil || !ok {
		return 0, ok, err
	}
	if value != float64(int64(value)) {
		return 0, false, invalid("Invalid input: expected int at %s", key)
	}
	return int64(value), true, nil
}

func boolField(fields map[string]json.RawMessage, key string, optional bool) (bool, bool, error) {
	raw, ok := fields[key]
	if !ok {
		if optional {
			return false, false, nil
		}
		return false, false, invalid("Invalid input: expected boolean at %s", key)
	}
	var value bool
	if isNull(raw) || json.Unmarshal(raw, &value) != nil {
		return false, false, invalid("Invalid input: expected boolean at %s", key)
	}
	return value, true, nil
}

func remotePathField(fields map[string]json.RawMessage, key string, optional bool) (string, bool, error) {
	value, ok, err := stringField(fields, key, optional)
	if err != nil || !ok {
		return value, ok, err
	}
	if !IsRemotePath(value) {
		return "", false, invalid("expected an absolute POSIX path at %s", key)
	}
	return value, true, nil
}

func enumField(fields map[string]json.RawMessage, key string, optional bool, values ...string) (string, bool, error) {
	value, ok, err := stringField(fields, key, optional)
	if err != nil || !ok {
		return value, ok, err
	}
	if !containsString(values, value) {
		return "", false, invalid("Invalid option at %s", key)
	}
	return value, true, nil
}

// Null is z.null().
func Null(raw json.RawMessage) (struct{}, error) {
	if !isNull(raw) {
		return struct{}{}, invalid("Invalid input: expected null")
	}
	return struct{}{}, nil
}

// Unknown is z.unknown(): the raw value.
func Unknown(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }

// String is z.string().
func String(raw json.RawMessage) (string, error) {
	var value string
	if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &value) != nil {
		return "", invalid("Invalid input: expected string")
	}
	return value, nil
}

// Bool is z.boolean().
func Bool(raw json.RawMessage) (bool, error) {
	var value bool
	if isNull(raw) || json.Unmarshal(raw, &value) != nil {
		return false, invalid("Invalid input: expected boolean")
	}
	return value, nil
}

// ParseTarget is DSH `targetSchema`.
func ParseTarget(raw json.RawMessage) (dshfs.FsTarget, error) {
	fields, err := object(raw, "targetKey", "displayPath")
	if err != nil {
		return dshfs.FsTarget{}, err
	}
	key, _, err := remotePathField(fields, "targetKey", false)
	if err != nil {
		return dshfs.FsTarget{}, err
	}
	display, _, err := stringField(fields, "displayPath", false)
	if err != nil {
		return dshfs.FsTarget{}, err
	}
	return dshfs.FsTarget{TargetKey: dshfs.FsTargetKey(key), DisplayPath: display}, nil
}

// ParsePolicy is DSH `policySchema`: a resolved file-effect policy; the
// remote helper owns path canonicalization.
func ParsePolicy(raw json.RawMessage) (sandbox.SandboxExecutionPolicy, error) {
	fields, err := object(raw, "mode", "workspaceRoot", "additionalWritableRoots", "sessionId")
	if err != nil {
		return sandbox.SandboxExecutionPolicy{}, err
	}
	var policy sandbox.SandboxExecutionPolicy
	if policy.Mode, _, err = enumField(fields, "mode", false, sandbox.ModeReadOnly, sandbox.ModeWorkspaceWrite, sandbox.ModeDangerFullAccess); err != nil {
		return policy, err
	}
	if policy.WorkspaceRoot, _, err = remotePathField(fields, "workspaceRoot", false); err != nil {
		return policy, err
	}
	if rawRoots, ok := fields["additionalWritableRoots"]; ok {
		var roots []json.RawMessage
		if isNull(rawRoots) || json.Unmarshal(rawRoots, &roots) != nil {
			return policy, invalid("Invalid input: expected array at additionalWritableRoots")
		}
		policy.AdditionalWritableRoots = []string{}
		for _, root := range roots {
			value, err := String(root)
			if err != nil || !IsRemotePath(value) {
				return policy, invalid("expected an absolute POSIX path at additionalWritableRoots")
			}
			policy.AdditionalWritableRoots = append(policy.AdditionalWritableRoots, value)
		}
	}
	if policy.SessionID, _, err = stringField(fields, "sessionId", true); err != nil {
		return policy, err
	}
	return policy, nil
}

// ParseIntent is DSH `intentSchema` (guarded write intent).
func ParseIntent(raw json.RawMessage) (dshfs.FsWriteIntent, error) {
	var probe struct {
		Kind string `json:"kind"`
	}
	_ = json.Unmarshal(raw, &probe)
	switch probe.Kind {
	case "createIfAbsent":
		if _, err := object(raw, "kind"); err != nil {
			return dshfs.FsWriteIntent{}, err
		}
		return dshfs.FsWriteIntent{Kind: probe.Kind}, nil
	case "replaceIfVersion":
		fields, err := object(raw, "kind", "version")
		if err != nil {
			return dshfs.FsWriteIntent{}, err
		}
		version, _, err := stringField(fields, "version", false)
		if err != nil {
			return dshfs.FsWriteIntent{}, err
		}
		return dshfs.FsWriteIntent{Kind: probe.Kind, Version: dshfs.FsVersion(version)}, nil
	}
	return dshfs.FsWriteIntent{}, invalid("Invalid discriminator value at kind")
}

// ParseEdit is DSH `editSchema` (literal text edit).
func ParseEdit(raw json.RawMessage) (dshfs.FsEditRequest, error) {
	fields, err := object(raw, "oldString", "newString", "replaceAll")
	if err != nil {
		return dshfs.FsEditRequest{}, err
	}
	var edit dshfs.FsEditRequest
	if edit.OldString, _, err = stringField(fields, "oldString", false); err != nil {
		return edit, err
	}
	if edit.NewString, _, err = stringField(fields, "newString", false); err != nil {
		return edit, err
	}
	edit.ReplaceAll, _, err = boolField(fields, "replaceAll", false)
	return edit, err
}

// ParseVersionGuard is DSH `versionGuardSchema`.
func ParseVersionGuard(raw json.RawMessage) (dshfs.FsVersion, error) {
	fields, err := object(raw, "version")
	if err != nil {
		return "", err
	}
	version, _, err := stringField(fields, "version", false)
	return dshfs.FsVersion(version), err
}

func stringArray(raw json.RawMessage, key string) ([]string, error) {
	var items []json.RawMessage
	if isNull(raw) || json.Unmarshal(raw, &items) != nil {
		return nil, invalid("Invalid input: expected array at %s", key)
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		value, err := String(item)
		if err != nil {
			return nil, invalid("Invalid input: expected string at %s", key)
		}
		out = append(out, value)
	}
	return out, nil
}

// ParseHunk is DSH `hunkSchema` (parsed patch hunk admitted at the remote
// JSON boundary).
func ParseHunk(raw json.RawMessage) (fspatch.PatchHunk, error) {
	fields, err := object(raw, "lineNumber", "context", "oldLines", "newLines", "isEndOfFile")
	if err != nil {
		return fspatch.PatchHunk{}, err
	}
	var hunk fspatch.PatchHunk
	line, _, err := intField(fields, "lineNumber", false)
	if err != nil {
		return hunk, err
	}
	if line <= 0 {
		return hunk, invalid("Too small: expected number to be >0 at lineNumber")
	}
	hunk.LineNumber = int(line)
	if context, ok, err := stringField(fields, "context", true); err != nil {
		return hunk, err
	} else if ok {
		hunk.Context = &context
	}
	if raw, ok := fields["oldLines"]; ok {
		if hunk.OldLines, err = stringArray(raw, "oldLines"); err != nil {
			return hunk, err
		}
	} else {
		return hunk, invalid("Invalid input: expected array at oldLines")
	}
	if raw, ok := fields["newLines"]; ok {
		if hunk.NewLines, err = stringArray(raw, "newLines"); err != nil {
			return hunk, err
		}
	} else {
		return hunk, invalid("Invalid input: expected array at newLines")
	}
	hunk.IsEndOfFile, _, err = boolField(fields, "isEndOfFile", false)
	return hunk, err
}

// ParseHunks is `z.array(hunkSchema)`.
func ParseHunks(raw json.RawMessage) ([]fspatch.PatchHunk, error) {
	var items []json.RawMessage
	if isNull(raw) || json.Unmarshal(raw, &items) != nil {
		return nil, invalid("Invalid input: expected array")
	}
	out := make([]fspatch.PatchHunk, 0, len(items))
	for _, item := range items {
		hunk, err := ParseHunk(item)
		if err != nil {
			return nil, err
		}
		out = append(out, hunk)
	}
	return out, nil
}

// ParseMoveOptions is DSH `moveOptionsSchema`.
func ParseMoveOptions(raw json.RawMessage) (dshfs.MoveOptions, error) {
	fields, err := object(raw, "hunks", "expectedSource", "expectedDestination")
	if err != nil {
		return dshfs.MoveOptions{}, err
	}
	var options dshfs.MoveOptions
	if raw, ok := fields["hunks"]; ok {
		if options.Hunks, err = ParseHunks(raw); err != nil {
			return options, err
		}
	}
	if raw, ok := fields["expectedSource"]; ok {
		version, err := ParseVersionGuard(raw)
		if err != nil {
			return options, err
		}
		options.ExpectedSource = &version
	}
	if raw, ok := fields["expectedDestination"]; ok {
		intent, err := ParseIntent(raw)
		if err != nil {
			return options, err
		}
		options.ExpectedDestination = &intent
	}
	return options, nil
}

// ParseEnvironment is DSH `environmentSchema`: explicit child environment;
// a nil value encodes an environment tombstone.
func ParseEnvironment(raw json.RawMessage) (map[string]*string, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, invalid("Invalid input: expected record")
	}
	env := make(map[string]*string, len(fields))
	for key, value := range fields {
		if isNull(value) {
			env[key] = nil
			continue
		}
		text, err := String(value)
		if err != nil {
			return nil, invalid("Invalid input: expected string or null at %s", key)
		}
		env[key] = &text
	}
	return env, nil
}

// SpawnCollection is one collected output disposition.
type SpawnCollection struct {
	MaxBytes int64
	// SpillMaxBytes is the spill cap, 0 without spill.
	SpillMaxBytes int64
}

// SpawnOutput is `'pipe' | 'inherit' | collection`.
type SpawnOutput struct {
	// Kind is `pipe`, `inherit`, or `collect`.
	Kind    string
	Collect SpawnCollection
}

// SpawnStdio is the ordinary-process stdio selection.
type SpawnStdio struct {
	// Stdin is `ignore`, `pipe`, or `data` (with StdinData).
	Stdin     string
	StdinData string
	Stdout    SpawnOutput
	Stderr    SpawnOutput
	Control   bool
}

// SpawnTerminal is the terminal-process selection.
type SpawnTerminal struct {
	TerminalType  string
	Rows          int
	Cols          int
	ShellActivity bool
}

// SpawnRequest is DSH `spawnSchema`: an ordinary or terminal process
// requested by a trusted SSH client.
type SpawnRequest struct {
	Argv     []string
	Cwd      string
	Env      map[string]*string
	GraceMs  float64
	Stdio    *SpawnStdio
	Terminal *SpawnTerminal
}

func parseSpawnOutput(raw json.RawMessage, key string) (SpawnOutput, error) {
	if text, err := String(raw); err == nil {
		if text == "pipe" || text == "inherit" {
			return SpawnOutput{Kind: text}, nil
		}
		return SpawnOutput{}, invalid("Invalid input at stdio.%s", key)
	}
	fields, err := object(raw, "maxBytes", "spill")
	if err != nil {
		return SpawnOutput{}, err
	}
	maxBytes, _, err := intField(fields, "maxBytes", false)
	if err != nil || maxBytes <= 0 {
		return SpawnOutput{}, invalid("Invalid input at stdio.%s.maxBytes", key)
	}
	out := SpawnOutput{Kind: "collect", Collect: SpawnCollection{MaxBytes: maxBytes}}
	if rawSpill, ok := fields["spill"]; ok {
		spill, err := object(rawSpill, "maxBytes")
		if err != nil {
			return SpawnOutput{}, err
		}
		spillMax, _, err := intField(spill, "maxBytes", false)
		if err != nil || spillMax <= 0 {
			return SpawnOutput{}, invalid("Invalid input at stdio.%s.spill.maxBytes", key)
		}
		out.Collect.SpillMaxBytes = spillMax
	}
	return out, nil
}

// ParseSpawnRequest is DSH `spawnSchema`.
func ParseSpawnRequest(raw json.RawMessage) (SpawnRequest, error) {
	fields, err := object(raw, "argv", "cwd", "env", "graceMs", "stdio", "terminal")
	if err != nil {
		return SpawnRequest{}, err
	}
	var request SpawnRequest
	rawArgv, ok := fields["argv"]
	if !ok {
		return request, invalid("Invalid input: expected array at argv")
	}
	if request.Argv, err = stringArray(rawArgv, "argv"); err != nil {
		return request, err
	}
	if len(request.Argv) < 1 {
		return request, invalid("Too small: expected array to have >=1 items at argv")
	}
	for _, arg := range request.Argv {
		if strings.Contains(arg, "\x00") {
			return request, invalid("Invalid input at argv")
		}
	}
	if request.Cwd, _, err = remotePathField(fields, "cwd", false); err != nil {
		return request, err
	}
	if rawEnv, ok := fields["env"]; ok {
		if request.Env, err = ParseEnvironment(rawEnv); err != nil {
			return request, err
		}
	}
	grace, _, err := intField(fields, "graceMs", false)
	if err != nil || grace <= 0 || grace > 2_147_483_647 {
		return request, invalid("Invalid input at graceMs")
	}
	request.GraceMs = float64(grace)
	if rawStdio, ok := fields["stdio"]; ok {
		stdio, err := object(rawStdio, "stdin", "stdout", "stderr", "control")
		if err != nil {
			return request, err
		}
		var out SpawnStdio
		rawStdin, ok := stdio["stdin"]
		if !ok {
			return request, invalid("Invalid input at stdio.stdin")
		}
		if text, err := String(rawStdin); err == nil {
			if text != "ignore" && text != "pipe" {
				return request, invalid("Invalid input at stdio.stdin")
			}
			out.Stdin = text
		} else {
			data, err := object(rawStdin, "data")
			if err != nil {
				return request, err
			}
			if out.StdinData, _, err = stringField(data, "data", false); err != nil {
				return request, err
			}
			out.Stdin = "data"
		}
		for _, name := range []string{"stdout", "stderr"} {
			rawOut, ok := stdio[name]
			if !ok {
				return request, invalid("Invalid input at stdio.%s", name)
			}
			parsed, err := parseSpawnOutput(rawOut, name)
			if err != nil {
				return request, err
			}
			if name == "stdout" {
				out.Stdout = parsed
			} else {
				out.Stderr = parsed
			}
		}
		if rawControl, ok := stdio["control"]; ok {
			if text, err := String(rawControl); err != nil || text != "pipe" {
				return request, invalid("Invalid input at stdio.control")
			}
			out.Control = true
		}
		request.Stdio = &out
	}
	if rawTerminal, ok := fields["terminal"]; ok {
		terminal, err := object(rawTerminal, "terminalType", "rows", "cols", "shellActivity")
		if err != nil {
			return request, err
		}
		var out SpawnTerminal
		if out.TerminalType, _, err = stringField(terminal, "terminalType", false); err != nil || out.TerminalType == "" {
			return request, invalid("Invalid input at terminal.terminalType")
		}
		rows, _, err := intField(terminal, "rows", false)
		if err != nil || rows <= 0 {
			return request, invalid("Invalid input at terminal.rows")
		}
		cols, _, err := intField(terminal, "cols", false)
		if err != nil || cols <= 0 {
			return request, invalid("Invalid input at terminal.cols")
		}
		out.Rows, out.Cols = int(rows), int(cols)
		if out.ShellActivity, _, err = boolField(terminal, "shellActivity", true); err != nil {
			return request, err
		}
		request.Terminal = &out
	}
	if (request.Stdio == nil) == (request.Terminal == nil) {
		return request, invalid("select ordinary or terminal execution")
	}
	return request, nil
}

// Hello is DSH `helloSchema`: the connection handshake binds sockets and
// workspace to one helper process.
type Hello struct {
	Protocol      int    `json:"protocol"`
	Hash          string `json:"hash"`
	Kind          string `json:"kind"`
	Platform      string `json:"platform"`
	NodeVersion   string `json:"nodeVersion"`
	Executable    string `json:"executable"`
	Root          string `json:"root"`
	Workspace     string `json:"workspace"`
	BootstrapHash string `json:"bootstrapHash,omitempty"`
}

// ParseHello is DSH `helloSchema.parse`.
func ParseHello(raw json.RawMessage) (Hello, error) {
	fields, err := object(raw, "protocol", "hash", "kind", "platform", "nodeVersion", "executable", "root", "workspace", "bootstrapHash")
	if err != nil {
		return Hello{}, err
	}
	var hello Hello
	protocol, _, err := numberField(fields, "protocol", false)
	if err != nil || protocol != SSH_PROTOCOL_VERSION {
		return hello, invalid("Invalid input: expected %d at protocol", SSH_PROTOCOL_VERSION)
	}
	hello.Protocol = SSH_PROTOCOL_VERSION
	if hello.Hash, _, err = stringField(fields, "hash", false); err != nil || !hex64Pattern.MatchString(hello.Hash) {
		return hello, invalid("Invalid string: must match pattern at hash")
	}
	if hello.Kind, _, err = enumField(fields, "kind", false, "node-script", "executable"); err != nil {
		return hello, err
	}
	if hello.Platform, _, err = enumField(fields, "platform", false, "linux", "darwin"); err != nil {
		return hello, err
	}
	if hello.NodeVersion, _, err = stringField(fields, "nodeVersion", false); err != nil {
		return hello, err
	}
	for _, f := range []struct {
		key string
		dst *string
	}{{"executable", &hello.Executable}, {"root", &hello.Root}, {"workspace", &hello.Workspace}} {
		if *f.dst, _, err = remotePathField(fields, f.key, false); err != nil {
			return hello, err
		}
	}
	if value, ok, err := stringField(fields, "bootstrapHash", true); err != nil {
		return hello, err
	} else if ok {
		if !hex64Pattern.MatchString(value) {
			return hello, invalid("Invalid string: must match pattern at bootstrapHash")
		}
		hello.BootstrapHash = value
	}
	return hello, nil
}

// SshStreamEndpoint is DSH `streamEndpointSchema`: a stream capability
// reaches only the authenticated SSH client and its helper.
type SshStreamEndpoint struct {
	Path       string `json:"path"`
	Capability string `json:"capability"`
}

// ParseStreamEndpoint is DSH `streamEndpointSchema.parse`.
func ParseStreamEndpoint(raw json.RawMessage) (SshStreamEndpoint, error) {
	fields, err := object(raw, "path", "capability")
	if err != nil {
		return SshStreamEndpoint{}, err
	}
	var endpoint SshStreamEndpoint
	if endpoint.Path, _, err = remotePathField(fields, "path", false); err != nil {
		return endpoint, err
	}
	if endpoint.Capability, _, err = stringField(fields, "capability", false); err != nil || !hex64Pattern.MatchString(endpoint.Capability) {
		return endpoint, invalid("Invalid string: must match pattern at capability")
	}
	return endpoint, nil
}

// StreamChannels are the prepared stream names in DSH order.
var StreamChannels = []string{"stdin", "stdout", "stderr", "control", "terminal"}

// Prepared is DSH `preparedSchema`: a prepared process and its
// independently authenticated stream endpoints.
type Prepared struct {
	ID      SshProcessId                 `json:"id"`
	Streams map[string]SshStreamEndpoint `json:"streams"`
}

// ParsePrepared is DSH `preparedSchema.parse`.
func ParsePrepared(raw json.RawMessage) (Prepared, error) {
	fields, err := object(raw, "id", "streams")
	if err != nil {
		return Prepared{}, err
	}
	var prepared Prepared
	id, _, err := stringField(fields, "id", false)
	if err != nil {
		return prepared, err
	}
	if prepared.ID, err = ParseProcessID(id); err != nil {
		return prepared, err
	}
	rawStreams, ok := fields["streams"]
	if !ok {
		return prepared, invalid("Invalid input: expected record at streams")
	}
	streams, err := object(rawStreams, StreamChannels...)
	if err != nil {
		return prepared, err
	}
	prepared.Streams = map[string]SshStreamEndpoint{}
	for name, value := range streams {
		endpoint, err := ParseStreamEndpoint(value)
		if err != nil {
			return prepared, err
		}
		prepared.Streams[name] = endpoint
	}
	return prepared, nil
}

// Outcome is DSH `outcomeSchema`: direct process exit facts.
type Outcome struct {
	ExitCode *int    `json:"exitCode"`
	Signal   *string `json:"signal"`
}

// ParseOutcome is DSH `outcomeSchema.parse`.
func ParseOutcome(raw json.RawMessage) (Outcome, error) {
	fields, err := object(raw, "exitCode", "signal")
	if err != nil {
		return Outcome{}, err
	}
	var outcome Outcome
	rawExit, ok := fields["exitCode"]
	if !ok {
		return outcome, invalid("Invalid input at exitCode")
	}
	if !isNull(rawExit) {
		code, _, err := intField(fields, "exitCode", false)
		if err != nil {
			return outcome, err
		}
		value := int(code)
		outcome.ExitCode = &value
	}
	rawSignal, ok := fields["signal"]
	if !ok {
		return outcome, invalid("Invalid input at signal")
	}
	if !isNull(rawSignal) {
		signal, err := String(rawSignal)
		if err != nil {
			return outcome, invalid("Invalid input at signal")
		}
		outcome.Signal = &signal
	}
	return outcome, nil
}

// OutputSnapshot is DSH `outputSnapshotSchema`: a bounded raw tail
// positioned in whole-stream byte coordinates.
type OutputSnapshot struct {
	// Tail is base64 on the wire.
	Tail       string `json:"tail"`
	TotalBytes int64  `json:"totalBytes"`
}

// ParseOutputSnapshot is DSH `outputSnapshotSchema.parse`.
func ParseOutputSnapshot(raw json.RawMessage) (OutputSnapshot, error) {
	fields, err := object(raw, "tail", "totalBytes")
	if err != nil {
		return OutputSnapshot{}, err
	}
	var snapshot OutputSnapshot
	if snapshot.Tail, _, err = stringField(fields, "tail", false); err != nil {
		return snapshot, err
	}
	if _, err := base64.StdEncoding.Strict().DecodeString(snapshot.Tail); err != nil {
		return snapshot, invalid("Invalid base64-encoded string at tail")
	}
	total, _, err := intField(fields, "totalBytes", false)
	if err != nil || total < 0 {
		return snapshot, invalid("Invalid input at totalBytes")
	}
	snapshot.TotalBytes = total
	return snapshot, nil
}

// OutputSnapshotFrameLimit bounds one encoded tail and its RPC envelope by
// the declared collection budget, capped by the helper protocol ceiling.
func OutputSnapshotFrameLimit(maxBytes int) int {
	return min(64*1024*1024, maxBytes*2+1024)
}

// Completion is DSH `doneSchema`: direct exit, retained output snapshots,
// and optional complete spill locations.
type Completion struct {
	Outcome   Outcome                   `json:"outcome"`
	Spills    map[string]string         `json:"spills"`
	Collected map[string]OutputSnapshot `json:"collected"`
}

// MarshalJSON keeps the empty objects DSH sends.
func (c Completion) MarshalJSON() ([]byte, error) {
	type wire Completion
	out := wire(c)
	if out.Spills == nil {
		out.Spills = map[string]string{}
	}
	if out.Collected == nil {
		out.Collected = map[string]OutputSnapshot{}
	}
	return json.Marshal(out)
}

// ParseCompletion is DSH `doneSchema.parse`.
func ParseCompletion(raw json.RawMessage) (Completion, error) {
	fields, err := object(raw, "outcome", "spills", "collected")
	if err != nil {
		return Completion{}, err
	}
	var done Completion
	rawOutcome, ok := fields["outcome"]
	if !ok {
		return done, invalid("Invalid input at outcome")
	}
	if done.Outcome, err = ParseOutcome(rawOutcome); err != nil {
		return done, err
	}
	rawSpills, ok := fields["spills"]
	if !ok {
		return done, invalid("Invalid input at spills")
	}
	spills, err := object(rawSpills, "stdout", "stderr")
	if err != nil {
		return done, err
	}
	done.Spills = map[string]string{}
	for name := range spills {
		if done.Spills[name], _, err = remotePathField(spills, name, false); err != nil {
			return done, err
		}
	}
	rawCollected, ok := fields["collected"]
	if !ok {
		return done, invalid("Invalid input at collected")
	}
	collected, err := object(rawCollected, "stdout", "stderr")
	if err != nil {
		return done, err
	}
	done.Collected = map[string]OutputSnapshot{}
	for name, value := range collected {
		if done.Collected[name], err = ParseOutputSnapshot(value); err != nil {
			return done, err
		}
	}
	return done, nil
}

// Foreground is DSH `foregroundSchema` (nil = null).
type Foreground struct {
	ProcessGroupID int  `json:"processGroupId"`
	InputWaiting   bool `json:"inputWaiting"`
}

// ParseForeground is DSH `foregroundSchema.parse`.
func ParseForeground(raw json.RawMessage) (*Foreground, error) {
	if isNull(raw) {
		return nil, nil
	}
	fields, err := object(raw, "processGroupId", "inputWaiting")
	if err != nil {
		return nil, err
	}
	group, _, err := intField(fields, "processGroupId", false)
	if err != nil || group <= 0 {
		return nil, invalid("Invalid input at processGroupId")
	}
	waiting, _, err := boolField(fields, "inputWaiting", false)
	if err != nil {
		return nil, err
	}
	return &Foreground{ProcessGroupID: int(group), InputWaiting: waiting}, nil
}

// TerminalActivity is DSH `terminalActivitySchema`.
type TerminalActivity struct {
	State    string `json:"state"`
	Revision int64  `json:"revision"`
}

// ParseTerminalActivity is DSH `terminalActivitySchema.parse`.
func ParseTerminalActivity(raw json.RawMessage) (TerminalActivity, error) {
	fields, err := object(raw, "state", "revision")
	if err != nil {
		return TerminalActivity{}, err
	}
	var activity TerminalActivity
	if activity.State, _, err = enumField(fields, "state", false, "idle", "busy", "unknown"); err != nil {
		return activity, err
	}
	revision, _, err := intField(fields, "revision", false)
	if err != nil || revision < 0 || revision > 9007199254740991 {
		return activity, invalid("Invalid input at revision")
	}
	activity.Revision = revision
	return activity, nil
}
