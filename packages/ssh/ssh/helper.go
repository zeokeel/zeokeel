// Port of DSH packages/ssh/ssh/src/helper.ts.
//
// Private POSIX SSH helper; filesystem and process effects use the
// installed local providers (session-projection, sandbox-policy, fs-sandbox,
// subprocess-local, sandbox-local) mounted in a private Context.

package ssh

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"iter"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fssandbox "github.com/zeokeel/zeokeel/packages/fs/fs-sandbox"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	sandboxlocal "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-local"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	"github.com/zeokeel/zeokeel/packages/util/crypto"
)

const (
	helperMaxFrameBytes = 64 * 1024 * 1024
	maxTextBytes        = 8 * 1024 * 1024
)

// HelperTransport is the private helper's authenticated transport and
// process lifetime.
type HelperTransport struct {
	// Input is the authenticated request bytes from OpenSSH.
	Input io.Reader
	// Output carries responses only over OpenSSH exec stdout.
	Output io.Writer
	// EntryPath is the installed entry whose digest is compared by the client.
	EntryPath string
	// Kind is `node-script` or `executable` (the entry includes its own runtime).
	Kind string
	// Signal terminates the process; it joins the same cleanup as transport loss.
	Signal context.Context
	// Platform replaces runtime.GOOS (Go-only test seam).
	Platform string
}

type helperServices struct {
	root    cordis.Context
	fs      dshfs.FileSystem
	process subprocess.Runtime
	sandbox sandbox.SandboxProvider
}

func mountHelperServices() (*helperServices, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	root := cordis.Root()
	for _, mount := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{sessionprojection.Plugin{}, nil},
		{&sandboxpolicy.Plugin{}, map[string]any{"mode": "read-only", "workspaceRoot": cwd}},
		{fssandbox.Plugin{}, map[string]any{"cwd": cwd}},
		{subprocesslocal.Plugin{}, nil},
		{&sandboxlocal.Plugin{}, map[string]any{}},
	} {
		fiber, err := root.Plugin(mount.plugin, mount.config)
		if err == nil {
			err = fiber.Error()
		}
		if err != nil {
			_ = root.DisposeAll()
			return nil, err
		}
	}
	services := &helperServices{root: root}
	var ok bool
	if services.fs, ok = cordis.Get(root, dshfs.Key); !ok {
		_ = root.DisposeAll()
		return nil, errors.New("SSH helper: fs service unavailable")
	}
	services.process, _ = cordis.Get(root, subprocess.Key)
	services.sandbox, _ = cordis.Get(root, sandbox.Key)
	return services, nil
}

type textIterator struct {
	mu     sync.Mutex
	next   func() (string, error, bool)
	stop   func()
	cancel context.CancelCauseFunc
}

func sha256File(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// RunSshHelper runs a helper until its channel closes or its client lease
// expires.
func RunSshHelper(transport HelperTransport) error {
	platform := transport.Platform
	if platform == "" {
		platform = runtime.GOOS
	}
	if platform != "linux" && platform != "darwin" {
		return errors.New("SSH helper requires a POSIX host")
	}
	signal := transport.Signal
	if signal == nil {
		signal = context.Background()
	}
	if signal.Err() != nil {
		return context.Cause(signal)
	}
	services, err := mountHelperServices()
	if err != nil {
		return err
	}
	ctx := services.root
	root, err := os.MkdirTemp("/tmp", "dsh-ssh-")
	if err != nil {
		_ = ctx.DisposeAll()
		return err
	}
	processes := NewRemoteProcesses(ctx, root, SSH_MAX_PROCESS_HANDLES, 30_000)
	lifetime, abortLifetime := context.WithCancelCause(context.Background())

	var mu sync.Mutex
	iterators := map[SshTextStreamId]*textIterator{}
	var lease *time.Timer
	leaseMs := 30_000.0
	initialized := false
	workspace, _ := os.Getwd()
	var cleanupOnce sync.Once
	var cleanupErr error
	var cleanupStarted bool
	var peer *SshRpcPeer

	closeHelper := func() error {
		cleanupOnce.Do(func() {
			mu.Lock()
			cleanupStarted = true
			if lease != nil {
				lease.Stop()
			}
			records := make([]*textIterator, 0, len(iterators))
			for _, record := range iterators {
				records = append(records, record)
			}
			iterators = map[SshTextStreamId]*textIterator{}
			mu.Unlock()
			abortLifetime(errors.New("SSH helper is closing"))
			for _, record := range records {
				record.cancel(context.Cause(lifetime))
				record.mu.Lock()
				record.stop()
				record.mu.Unlock()
			}
			cleanupErr = processes.Close()
			if err := ctx.DisposeAll(); err != nil && cleanupErr == nil {
				cleanupErr = err
			}
			if err := os.RemoveAll(root); err != nil && cleanupErr == nil {
				cleanupErr = err
			}
		})
		return cleanupErr
	}
	touchLease := func() {
		mu.Lock()
		defer mu.Unlock()
		if lease != nil {
			lease.Stop()
		}
		lease = time.AfterFunc(time.Duration(leaseMs)*time.Millisecond, func() {
			peer.Close(errors.New("SSH helper client lease expired"))
		})
	}
	fs, process := services.fs, services.process
	policy := func(raw json.RawMessage, signal context.Context) (*sandbox.SandboxExecutionPolicy, error) {
		parsed, err := ParsePolicy(raw)
		if err != nil {
			return nil, err
		}
		target, err := fs.Resolve(signal, parsed.WorkspaceRoot, dshfs.ResolveOptions{})
		if err != nil {
			return nil, err
		}
		parsed.WorkspaceRoot = fs.ProcessPath(target)
		return &parsed, nil
	}

	handler := func(requestCtx context.Context, method string, raw json.RawMessage) (any, error) {
		signal, cancel := context.WithCancelCause(requestCtx)
		defer cancel(nil)
		stop := context.AfterFunc(lifetime, func() { cancel(context.Cause(lifetime)) })
		defer stop()
		if method == "hello" {
			mu.Lock()
			already := initialized
			mu.Unlock()
			if already {
				return nil, errors.New("SSH helper handshake already completed")
			}
			fields, err := object(raw, "protocol", "workspace", "leaseMs", "bootstrapPath")
			if err != nil {
				return nil, err
			}
			if protocol, _, err := numberField(fields, "protocol", false); err != nil || protocol != SSH_PROTOCOL_VERSION {
				return nil, invalid("Invalid input: expected %d at protocol", SSH_PROTOCOL_VERSION)
			}
			requested, _, err := remotePathField(fields, "workspace", false)
			if err != nil {
				return nil, err
			}
			lease, _, err := intField(fields, "leaseMs", false)
			if err != nil || lease < 3000 || lease > 600_000 {
				return nil, invalid("Invalid input at leaseMs")
			}
			bootstrapPath, hasBootstrap, err := remotePathField(fields, "bootstrapPath", true)
			if err != nil {
				return nil, err
			}
			if transport.Kind == "executable" && hasBootstrap {
				return nil, errors.New("Executable SSH helper uses its embedded PTC bootstrap")
			}
			target, err := fs.Resolve(signal, requested, dshfs.ResolveOptions{})
			if err != nil {
				return nil, err
			}
			mu.Lock()
			workspace = fs.ProcessPath(target)
			leaseMs = float64(lease)
			initialized = true
			mu.Unlock()
			touchLease()
			hash, err := sha256File(transport.EntryPath)
			if err != nil {
				return nil, err
			}
			executable, err := os.Executable()
			if err != nil {
				return nil, err
			}
			// Node's process.execPath is the realpath of the binary; os.Executable is
			// not resolved on every platform (darwin reports /var/... not /private/var/...).
			if real, rerr := filepath.EvalSymlinks(executable); rerr == nil {
				executable = real
			}
			hello := Hello{
				Protocol: SSH_PROTOCOL_VERSION, Hash: hash, Kind: transport.Kind, Platform: platform,
				NodeVersion: runtime.Version(), Executable: executable, Root: root, Workspace: workspace,
			}
			if hasBootstrap {
				if hello.BootstrapHash, err = sha256File(bootstrapPath); err != nil {
					return nil, err
				}
			}
			return hello, nil
		}
		mu.Lock()
		accepting := initialized && !cleanupStarted
		currentWorkspace := workspace
		mu.Unlock()
		if !accepting {
			return nil, errors.New("SSH helper is not accepting operations")
		}
		processID := func() (SshProcessId, error) {
			fields, err := object(raw, "id")
			if err != nil {
				return "", err
			}
			id, _, err := stringField(fields, "id", false)
			if err != nil {
				return "", err
			}
			return ParseProcessID(id)
		}
		target := func(key string, fields map[string]json.RawMessage) (dshfs.FsTarget, error) {
			value, ok := fields[key]
			if !ok {
				return dshfs.FsTarget{}, invalid("Invalid input: expected object at %s", key)
			}
			return ParseTarget(value)
		}
		switch method {
		case "heartbeat":
			if _, err := object(raw); err != nil {
				return nil, err
			}
			touchLease()
			return nil, nil
		case "close":
			if _, err := object(raw); err != nil {
				return nil, err
			}
			return nil, closeHelper()
		case "process.prepare":
			return processes.Prepare(raw)
		case "process.start":
			id, err := processID()
			if err != nil {
				return nil, err
			}
			return processes.Start(signal, id)
		case "process.done":
			id, err := processID()
			if err != nil {
				return nil, err
			}
			return processes.Done(id)
		case "process.wait":
			id, err := processID()
			if err != nil {
				return nil, err
			}
			return processes.Wait(signal, id)
		case "process.terminate":
			id, err := processID()
			if err != nil {
				return nil, err
			}
			return nil, processes.Terminate(id)
		case "terminal.environment":
			if _, err := object(raw); err != nil {
				return nil, err
			}
			return process.TerminalEnvironment(signal)
		case "terminal.resize":
			fields, err := object(raw, "id", "cols", "rows")
			if err != nil {
				return nil, err
			}
			idText, _, err := stringField(fields, "id", false)
			if err != nil {
				return nil, err
			}
			id, err := ParseProcessID(idText)
			if err != nil {
				return nil, err
			}
			cols, _, err := intField(fields, "cols", false)
			if err != nil || cols <= 0 {
				return nil, invalid("Invalid input at cols")
			}
			rows, _, err := intField(fields, "rows", false)
			if err != nil || rows <= 0 {
				return nil, invalid("Invalid input at rows")
			}
			return nil, processes.ResizeTerminal(id, int(cols), int(rows))
		case "terminal.write", "terminal.inspect", "terminal.activity", "terminal.signal":
			fields, err := object(raw, "id", "value")
			if err != nil {
				return nil, err
			}
			idText, _, err := stringField(fields, "id", false)
			if err != nil {
				return nil, err
			}
			id, err := ParseProcessID(idText)
			if err != nil {
				return nil, err
			}
			value, ok, err := stringField(fields, "value", true)
			if err != nil {
				return nil, err
			}
			var valuePtr *string
			if ok {
				valuePtr = &value
			}
			operation := map[string]string{"terminal.write": "write", "terminal.inspect": "inspect", "terminal.activity": "activity", "terminal.signal": "signal"}[method]
			return processes.Terminal(id, operation, valuePtr)
		case "executable":
			fields, err := object(raw, "command", "env")
			if err != nil {
				return nil, err
			}
			command, _, err := stringField(fields, "command", false)
			if err != nil {
				return nil, err
			}
			var env map[string]string
			if rawEnv, ok := fields["env"]; ok {
				parsed, err := ParseEnvironment(rawEnv)
				if err != nil {
					return nil, err
				}
				env = map[string]string{}
				for key, value := range parsed {
					if value != nil {
						env[key] = *value
					}
				}
			}
			resolved, err := process.ResolveExecutable(signal, command, env)
			if err != nil {
				var named interface{ ErrorName() string }
				if errors.As(err, &named) && named.ErrorName() == "SubprocessExecutableNotFoundError" {
					return nil, NewRemoteOperationError(err.Error(), "SUBPROCESS_EXECUTABLE_NOT_FOUND")
				}
				return nil, err
			}
			return resolved, nil
		case "sandbox":
			fields, err := object(raw, "argv", "policy")
			if err != nil {
				return nil, err
			}
			rawArgv, ok := fields["argv"]
			if !ok {
				return nil, invalid("Invalid input: expected array at argv")
			}
			argv, err := stringArray(rawArgv, "argv")
			if err != nil {
				return nil, err
			}
			if len(argv) < 1 {
				return nil, invalid("Too small: expected array to have >=1 items at argv")
			}
			rawPolicy, ok := fields["policy"]
			if !ok {
				return nil, invalid("Invalid input: expected object at policy")
			}
			resolved, err := policy(rawPolicy, signal)
			if err != nil {
				return nil, err
			}
			if resolved.Mode == sandbox.ModeDangerFullAccess {
				return nil, errors.New("Unconfined argv does not need a sandbox wrapper")
			}
			return services.sandbox.Confine(signal, argv, *resolved)
		case "fs.resolve", "fs.lstat":
			fields, err := object(raw, "path", "cwd")
			if err != nil {
				return nil, err
			}
			path, _, err := stringField(fields, "path", false)
			if err != nil {
				return nil, err
			}
			cwd, ok, err := remotePathField(fields, "cwd", true)
			if err != nil {
				return nil, err
			}
			if !ok {
				cwd = currentWorkspace
			}
			if method == "fs.resolve" {
				return fs.Resolve(signal, path, dshfs.ResolveOptions{Cwd: cwd})
			}
			info, err := fs.Lstat(signal, path, dshfs.ResolveOptions{Cwd: cwd})
			if err != nil || info == nil {
				return nil, err
			}
			return info, nil
		case "fs.stat", "fs.list", "fs.readText", "fs.stream":
			fields, err := object(raw, "target")
			if err != nil {
				return nil, err
			}
			t, err := target("target", fields)
			if err != nil {
				return nil, err
			}
			switch method {
			case "fs.stat":
				info, err := fs.Stat(signal, t)
				if err != nil || info == nil {
					return nil, err
				}
				return info, nil
			case "fs.list":
				return fs.ListDir(signal, t)
			case "fs.stream":
				mu.Lock()
				full := len(iterators) >= SSH_MAX_TEXT_STREAMS
				mu.Unlock()
				if full {
					return nil, errors.New("SSH text stream limit reached")
				}
				streamCtx, streamCancel := context.WithCancelCause(context.Background())
				stopStream := context.AfterFunc(signal, func() { streamCancel(context.Cause(signal)) })
				stream, err := fs.StreamText(streamCtx, t)
				stopStream()
				if err != nil {
					streamCancel(err)
					return nil, err
				}
				next, stopIter := iter.Pull2(stream)
				record := &textIterator{next: next, stop: stopIter, cancel: streamCancel}
				fail := func(err error) (any, error) {
					streamCancel(err)
					stopIter()
					return nil, err
				}
				if signal.Err() != nil {
					return fail(context.Cause(signal))
				}
				mu.Lock()
				if len(iterators) >= SSH_MAX_TEXT_STREAMS {
					mu.Unlock()
					return fail(errors.New("SSH text stream limit reached"))
				}
				id := SshTextStreamId(crypto.RandomUUID())
				iterators[id] = record
				mu.Unlock()
				return id, nil
			}
			stream, err := fs.StreamText(signal, t)
			if err != nil {
				return nil, err
			}
			text := []byte{}
			for chunk, err := range stream {
				if err != nil {
					return nil, err
				}
				if len(text)+len(chunk) > maxTextBytes {
					return nil, dshfs.NewFsError("SSH whole-text transfer exceeds its bounded frame budget; use streaming", "FS_TOO_LARGE", nil)
				}
				text = append(text, chunk...)
			}
			return string(text), nil
		case "fs.next", "fs.streamClose":
			fields, err := object(raw, "id")
			if err != nil {
				return nil, err
			}
			idText, _, err := stringField(fields, "id", false)
			if err != nil {
				return nil, err
			}
			id, err := ParseTextStreamID(idText)
			if err != nil {
				return nil, err
			}
			mu.Lock()
			record := iterators[id]
			if method == "fs.streamClose" && record != nil {
				delete(iterators, id)
			}
			mu.Unlock()
			if record == nil {
				return nil, errors.New("Unknown SSH text stream")
			}
			if method == "fs.streamClose" {
				record.cancel(errors.New("SSH text stream closed"))
				record.mu.Lock()
				record.stop()
				record.mu.Unlock()
				return nil, nil
			}
			abort := context.AfterFunc(signal, func() { record.cancel(context.Cause(signal)) })
			defer abort()
			drop := func(err error) (any, error) {
				mu.Lock()
				delete(iterators, id)
				mu.Unlock()
				record.cancel(err)
				record.mu.Lock()
				record.stop()
				record.mu.Unlock()
				return nil, err
			}
			if signal.Err() != nil {
				return drop(context.Cause(signal))
			}
			record.mu.Lock()
			value, err, more := record.next()
			record.mu.Unlock()
			if err != nil {
				return drop(err)
			}
			if !more {
				mu.Lock()
				delete(iterators, id)
				mu.Unlock()
				return map[string]any{"done": true, "value": ""}, nil
			}
			return map[string]any{"done": false, "value": value}, nil
		case "fs.readBytes", "fs.readRange":
			fields, err := object(raw, "target", "maxBytes", "offset", "length")
			if err != nil {
				return nil, err
			}
			t, err := target("target", fields)
			if err != nil {
				return nil, err
			}
			var bytes []byte
			if method == "fs.readBytes" {
				maxBytes, _, err := intField(fields, "maxBytes", false)
				if err != nil || maxBytes < 0 {
					return nil, invalid("Invalid input at maxBytes")
				}
				bytes, err = fs.ReadBytes(signal, t, min(maxBytes, maxTextBytes))
				if err != nil {
					return nil, err
				}
			} else {
				offset, _, err := intField(fields, "offset", false)
				if err != nil || offset < 0 {
					return nil, invalid("Invalid input at offset")
				}
				length, _, err := intField(fields, "length", false)
				if err != nil || length < 0 || length > maxTextBytes {
					return nil, invalid("Invalid input at length")
				}
				bytes, err = fs.ReadByteRange(signal, t, dshfs.ByteRange{Offset: offset, Length: length})
				if err != nil {
					return nil, err
				}
			}
			return base64.StdEncoding.EncodeToString(bytes), nil
		case "fs.writeBytes":
			fields, err := object(raw, "target", "data", "expected", "policy")
			if err != nil {
				return nil, err
			}
			t, err := target("target", fields)
			if err != nil {
				return nil, err
			}
			data, _, err := stringField(fields, "data", false)
			if err != nil {
				return nil, err
			}
			bytes, err := base64.StdEncoding.Strict().DecodeString(data)
			if err != nil {
				return nil, invalid("Invalid base64-encoded string at data")
			}
			var expected *dshfs.FsWriteIntent
			if rawExpected, ok := fields["expected"]; ok {
				intent, err := ParseIntent(rawExpected)
				if err != nil {
					return nil, err
				}
				expected = &intent
			}
			rawPolicy, ok := fields["policy"]
			if !ok {
				return nil, invalid("Invalid input: expected object at policy")
			}
			if len(bytes) > MAX_BYTE_WRITE_BYTES {
				return nil, dshfs.NewFsError("SSH byte write exceeds the 8 MiB limit", "FS_TOO_LARGE", nil)
			}
			resolved, err := policy(rawPolicy, signal)
			if err != nil {
				return nil, err
			}
			return fs.WriteBytes(signal, t, bytes, expected, resolved)
		case "fs.write", "fs.edit":
			fields, err := object(raw, "target", "content", "edit", "expected", "policy")
			if err != nil {
				return nil, err
			}
			t, err := target("target", fields)
			if err != nil {
				return nil, err
			}
			rawPolicy, ok := fields["policy"]
			if !ok {
				return nil, invalid("Invalid input: expected object at policy")
			}
			resolved, err := policy(rawPolicy, signal)
			if err != nil {
				return nil, err
			}
			rawExpected, hasExpected := fields["expected"]
			if method == "fs.write" {
				content, _, err := stringField(fields, "content", false)
				if err != nil {
					return nil, err
				}
				var expected *dshfs.FsWriteIntent
				if hasExpected {
					intent, err := ParseIntent(rawExpected)
					if err != nil {
						return nil, err
					}
					expected = &intent
				}
				return fs.WriteText(signal, t, content, expected, resolved)
			}
			rawEdit, ok := fields["edit"]
			if !ok {
				return nil, invalid("Invalid input: expected object at edit")
			}
			edit, err := ParseEdit(rawEdit)
			if err != nil {
				return nil, err
			}
			var expected *dshfs.FsVersion
			if hasExpected {
				version, err := ParseVersionGuard(rawExpected)
				if err != nil {
					return nil, err
				}
				expected = &version
			}
			return fs.EditText(signal, t, edit, expected, resolved)
		case "fs.patch", "fs.delete":
			allowed := []string{"target", "expected", "policy"}
			if method == "fs.patch" {
				allowed = append(allowed, "hunks")
			}
			fields, err := object(raw, allowed...)
			if err != nil {
				return nil, err
			}
			t, err := target("target", fields)
			if err != nil {
				return nil, err
			}
			var expected *dshfs.FsVersion
			if rawExpected, ok := fields["expected"]; ok {
				version, err := ParseVersionGuard(rawExpected)
				if err != nil {
					return nil, err
				}
				expected = &version
			}
			rawPolicy, ok := fields["policy"]
			if !ok {
				return nil, invalid("Invalid input: expected object at policy")
			}
			if method == "fs.patch" {
				rawHunks, ok := fields["hunks"]
				if !ok {
					return nil, invalid("Invalid input: expected array at hunks")
				}
				hunks, err := ParseHunks(rawHunks)
				if err != nil {
					return nil, err
				}
				resolved, err := policy(rawPolicy, signal)
				if err != nil {
					return nil, err
				}
				return fs.PatchText(signal, t, hunks, expected, resolved)
			}
			resolved, err := policy(rawPolicy, signal)
			if err != nil {
				return nil, err
			}
			return fs.DeleteFile(signal, t, expected, resolved)
		case "fs.move":
			fields, err := object(raw, "source", "destination", "options", "policy")
			if err != nil {
				return nil, err
			}
			source, err := target("source", fields)
			if err != nil {
				return nil, err
			}
			destination, err := target("destination", fields)
			if err != nil {
				return nil, err
			}
			rawOptions, ok := fields["options"]
			if !ok {
				return nil, invalid("Invalid input: expected object at options")
			}
			options, err := ParseMoveOptions(rawOptions)
			if err != nil {
				return nil, err
			}
			rawPolicy, ok := fields["policy"]
			if !ok {
				return nil, invalid("Invalid input: expected object at policy")
			}
			resolved, err := policy(rawPolicy, signal)
			if err != nil {
				return nil, err
			}
			return fs.MoveFile(signal, source, destination, options, resolved)
		}
		return nil, errors.New("Unknown SSH helper operation: " + method)
	}

	peer = NewSshRpcPeer(transport.Input, transport.Output, helperMaxFrameBytes, 128, handler)
	closed := make(chan struct{})
	peer.OnClosed(func(error) {
		go func() { _ = closeHelper() }()
		close(closed)
	})
	stopAbort := context.AfterFunc(signal, func() { peer.Close(errors.New("SSH helper transport was terminated")) })
	defer stopAbort()
	if signal.Err() == nil {
		touchLease()
	}
	<-closed
	return closeHelper()
}
