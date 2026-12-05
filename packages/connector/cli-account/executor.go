// Port of DSH packages/connector/cli-account/src/executor.ts.
//
// Bounded execution of one CLI executable through a subprocess runtime, with
// subprocess lifetime ownership.

package cliaccount

import (
	"context"
	"errors"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

const (
	stderrTailBytes        = 4096
	maxOutputBytes         = 1_048_576
	authorizationTimeoutMs = 600_000
	terminateGraceMs       = 2_000
	drainAfterExitMs       = 2_000
	timeoutCode            = "CLI_ACCOUNT_TIMEOUT"
)

// drainAfterExit is DRAIN_AFTER_EXIT_MS; tests shorten it.
var drainAfterExit = drainAfterExitMs * time.Millisecond

// userHome is Node `os.homedir()`.
var userHome = func() string {
	home, _ := os.UserHomeDir()
	return home
}

// CliCommandExecutorOptions are the program a plugin runs and its deadline
// for commands that do not wait for the user.
type CliCommandExecutorOptions struct {
	// Program is the name the CLI's guides run it by, used in diagnostics.
	Program string
	// Executable is the absolute path of the executable.
	Executable string
	// CommandTimeoutMs is the deadline in milliseconds, including executable lookup.
	CommandTimeoutMs float64
}

// CliCommandResult is one command that ran to exit; a nonzero exit is the
// caller's to interpret.
type CliCommandResult struct {
	ExitCode *int `json:"exitCode"`
	// Stdout is at most 1 MiB of stdout, in UTF-8 bytes.
	Stdout string `json:"stdout"`
	// Stderr is the last 4 KiB of stderr, in UTF-8 bytes, cut at a character boundary.
	Stderr string `json:"stderr"`
}

// CliRunOptions are how long one command may run and who observes its output.
type CliRunOptions struct {
	// AwaitsUser is whether the command waits for the user in a browser; it
	// then gets a fixed 10-minute deadline instead of the command deadline.
	AwaitsUser bool
	// OnLine receives each output line ("stdout" | "stderr"), without its
	// terminator, as the command writes it, and the unterminated rest at
	// exit. `\n`, `\r\n`, and a lone `\r` each end a line. A line longer than
	// its stream's limit, 1 MiB for stdout and 4 KiB for stderr in UTF-8
	// bytes, is skipped. Every call happens before Run returns; an error
	// fails the command (DSH: what onLine throws).
	OnLine func(stream, line string) error
}

type streamText struct {
	text       string
	overflowed bool
}

// lineSplitter is incremental line splitting over decoded text whose buffer
// never holds more than maxBytes UTF-8 bytes.
type lineSplitter struct {
	maxBytes            int
	emit                func(line string) error
	line                strings.Builder
	bytes               int
	skipping            bool
	afterCarriageReturn bool
}

var lineBreak = regexp.MustCompile(`\r\n|\r|\n`)

func (s *lineSplitter) append(piece string) {
	if s.skipping {
		return
	}
	s.bytes += len(piece)
	if s.bytes > s.maxBytes {
		s.skipping = true
		s.line.Reset()
	} else {
		s.line.WriteString(piece)
	}
}

func (s *lineSplitter) finish() error {
	var err error
	if !s.skipping {
		err = s.emit(s.line.String())
	}
	s.line.Reset()
	s.bytes = 0
	s.skipping = false
	return err
}

// push splits text into lines at `\n`, `\r\n`, or a lone `\r`, as Node's
// `readline` does, and skips a line longer than maxBytes whole.
func (s *lineSplitter) push(text string) error {
	start := 0
	for _, match := range lineBreak.FindAllStringIndex(text, -1) {
		// The `\n` of a `\r\n` pair split across two reads ends no second line.
		if s.afterCarriageReturn && match[0] == 0 && text[match[0]:match[1]] == "\n" {
			start = 1
			continue
		}
		s.append(text[start:match[0]])
		if err := s.finish(); err != nil {
			return err
		}
		start = match[1]
	}
	s.afterCarriageReturn = strings.HasSuffix(text, "\r")
	s.append(text[start:])
	return nil
}

func (s *lineSplitter) end() error {
	if s.line.Len() > 0 {
		return s.emit(s.line.String())
	}
	return nil
}

// utf8Tail is the longest suffix of text that fits in maxBytes UTF-8 bytes,
// cut at a character boundary; text itself when it fits.
func utf8Tail(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	start := len(text) - maxBytes
	// UTF-8 continuation bytes are 0b10xxxxxx; the first other byte starts a character.
	for text[start]&0xc0 == 0x80 {
		start++
	}
	return text[start:]
}

// utf8Decoder is Node's `setEncoding('utf8')` StringDecoder: it holds an
// incomplete trailing sequence until the next chunk and replaces invalid
// bytes with U+FFFD.
type utf8Decoder struct{ pending []byte }

func (d *utf8Decoder) write(chunk []byte) string {
	data := append(d.pending, chunk...)
	d.pending = nil
	// Hold back an incomplete (but so far valid) trailing sequence.
	cut := len(data)
	for i := len(data) - 1; i >= 0 && i >= len(data)-3; i-- {
		if data[i]&0xc0 != 0x80 {
			if !utf8.FullRune(data[i:]) {
				cut = i
			}
			break
		}
	}
	d.pending = append([]byte(nil), data[cut:]...)
	return decodeUTF8(data[:cut])
}

func (d *utf8Decoder) end() string {
	if len(d.pending) == 0 {
		return ""
	}
	d.pending = nil
	return "�"
}

func decodeUTF8(data []byte) string {
	if utf8.Valid(data) {
		return string(data)
	}
	var b strings.Builder
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		b.WriteRune(r)
		data = data[size:]
	}
	return b.String()
}

// readStream drains one pipe until it ends or cut closes it, reports its
// lines when observed, and keeps the head up to maxBytes or, for a tail, the
// last maxBytes, counted in UTF-8 bytes.
func readStream(stream io.Reader, name string, maxBytes int, tail bool, onLine func(stream, line string) error, cut *cutter) (streamText, error) {
	var result streamText
	if stream == nil {
		return result, nil
	}
	var lines *lineSplitter
	if onLine != nil {
		lines = &lineSplitter{maxBytes: maxBytes, emit: func(line string) error { return onLine(name, line) }}
	}
	decoder := &utf8Decoder{}
	headBytes := 0
	consume := func(chunk string) error {
		if chunk == "" {
			return nil
		}
		if lines != nil {
			if err := lines.push(chunk); err != nil {
				return err
			}
		}
		if tail {
			result.text = utf8Tail(result.text+chunk, maxBytes)
		} else if !result.overflowed {
			headBytes += len(chunk)
			if headBytes > maxBytes {
				result.overflowed = true
			} else {
				result.text += chunk
			}
		}
		return nil
	}
	buffer := make([]byte, 64*1024)
	for {
		n, err := stream.Read(buffer)
		if n > 0 && !cut.done() {
			if failure := consume(decoder.write(buffer[:n])); failure != nil {
				return result, failure
			}
		}
		if err != nil {
			// A cut stops reading on purpose; the output read before it is kept.
			if err != io.EOF && !cut.done() {
				return result, err
			}
			if !cut.done() {
				if failure := consume(decoder.end()); failure != nil {
					return result, failure
				}
			}
			break
		}
	}
	if lines != nil {
		if err := lines.end(); err != nil {
			return result, err
		}
	}
	return result, nil
}

// cutter stops the readers by closing the pipes they read.
type cutter struct {
	once    sync.Once
	closed  chan struct{}
	closers []io.Closer
}

func newCutter(closers ...io.Closer) *cutter {
	return &cutter{closed: make(chan struct{}), closers: closers}
}

func (c *cutter) abort() {
	c.once.Do(func() {
		close(c.closed)
		for _, closer := range c.closers {
			if closer != nil {
				_ = closer.Close()
			}
		}
	})
}

func (c *cutter) done() bool {
	select {
	case <-c.closed:
		return true
	default:
		return false
	}
}

// causedError is `new Error(message, { cause })`.
type causedError struct {
	message string
	cause   error
}

func (e *causedError) Error() string { return e.message }
func (e *causedError) Unwrap() error { return e.cause }

// CliCommandExecutor runs one plugin's CLI program and owns each command
// until its process exits.
type CliCommandExecutor struct {
	subprocess subprocess.Runtime
	options    CliCommandExecutorOptions
	lifetime   context.Context
	abort      context.CancelCauseFunc

	mu      sync.Mutex
	running sync.WaitGroup
}

// NewCliCommandExecutor builds an executor over the subprocess runtime.
func NewCliCommandExecutor(runtime subprocess.Runtime, options CliCommandExecutorOptions) *CliCommandExecutor {
	lifetime, abort := context.WithCancelCause(context.Background())
	return &CliCommandExecutor{subprocess: runtime, options: options, lifetime: lifetime, abort: abort}
}

// Run runs one command to process exit and returns its output whatever the
// exit code. Its pipes are read until they close, at most until 2 seconds
// after the subprocess runtime reports the exit, so the result does not wait
// for a descendant that inherited them; what the descendant writes after that
// is dropped. args are native arguments without the executable; signal is the
// caller cancellation (its cause is returned after the process exits).
func (e *CliCommandExecutor) Run(args []string, signal context.Context, options *CliRunOptions) (CliCommandResult, error) {
	e.mu.Lock()
	if e.lifetime.Err() != nil {
		e.mu.Unlock()
		return CliCommandResult{}, context.Cause(e.lifetime)
	}
	e.running.Add(1)
	e.mu.Unlock()
	defer e.running.Done()
	if options == nil {
		options = &CliRunOptions{}
	}
	return e.execute(args, signal, options)
}

// Dispose aborts owned commands, waits for their processes to exit, and
// refuses later commands.
func (e *CliCommandExecutor) Dispose() {
	e.mu.Lock()
	e.abort(errors.New(e.options.Program + ": plugin disposed"))
	e.mu.Unlock()
	e.running.Wait()
}

// CommandLine names a command for diagnostics: the program and its arguments
// joined by spaces.
func (e *CliCommandExecutor) CommandLine(args []string) string {
	return strings.Join(append([]string{e.options.Program}, args...), " ")
}

// anySignal is `AbortSignal.any`: cancelled with the first source's cause.
func anySignal(signals ...context.Context) (context.Context, func()) {
	merged, cancel := context.WithCancelCause(context.Background())
	stops := make([]func() bool, 0, len(signals))
	for _, signal := range signals {
		if signal == nil {
			continue
		}
		if signal.Err() != nil {
			cancel(context.Cause(signal))
			break
		}
		source := signal
		stops = append(stops, context.AfterFunc(source, func() { cancel(context.Cause(source)) }))
	}
	return merged, func() {
		for _, stop := range stops {
			stop()
		}
		cancel(context.Canceled)
	}
}

func (e *CliCommandExecutor) execute(args []string, upstream context.Context, options *CliRunOptions) (CliCommandResult, error) {
	timeoutMs := e.options.CommandTimeoutMs
	if options.AwaitsUser {
		timeoutMs = authorizationTimeoutMs
	}
	merged, release := anySignal(upstream, e.lifetime)
	defer release()
	limit, err := timeout.NewDeadline(merged, timeoutMs, timeoutCode)
	if err != nil {
		return CliCommandResult{}, err
	}
	defer limit.Dispose()
	result, err := e.collect(args, limit.Signal, options.OnLine)
	if err != nil {
		if timeout.TimeoutOf(limit.Signal, timeoutCode) == nil {
			return CliCommandResult{}, err
		}
		return CliCommandResult{}, &causedError{
			message: e.CommandLine(args) + " timed out after " + strconv.FormatFloat(timeoutMs, 'f', -1, 64) + "ms",
			cause:   err,
		}
	}
	return result, nil
}

type readOutcome struct {
	text streamText
	err  error
}

func (e *CliCommandExecutor) collect(args []string, signal context.Context, onLine func(stream, line string) error) (CliCommandResult, error) {
	executable, err := e.subprocess.ResolveExecutable(signal, e.options.Executable, nil)
	if signal.Err() != nil {
		return CliCommandResult{}, context.Cause(signal)
	}
	if err != nil {
		return CliCommandResult{}, err
	}
	handle, err := e.subprocess.Spawn(subprocess.SpawnSpec{
		Argv: append([]string{executable}, args...), Cwd: userHome(),
		Stdio:   subprocess.Stdio{Stdin: subprocess.StdinMode{Kind: subprocess.StdinIgnore}, Stdout: subprocess.Pipe(), Stderr: subprocess.Pipe()},
		GraceMs: terminateGraceMs, Signal: signal,
	})
	if err != nil {
		return CliCommandResult{}, err
	}
	stdout, stderr := handle.Stdout(), handle.Stderr()
	cut := newCutter(stdout, stderr)
	// One callback at a time: DSH runs both readers on one thread.
	var lineMu sync.Mutex
	var observe func(stream, line string) error
	if onLine != nil {
		observe = func(stream, line string) error {
			lineMu.Lock()
			defer lineMu.Unlock()
			return onLine(stream, line)
		}
	}
	outCh, errCh := make(chan readOutcome, 1), make(chan readOutcome, 1)
	failed := make(chan error, 2)
	read := func(stream io.Reader, name string, maxBytes int, tail bool, into chan readOutcome) {
		text, err := readStream(stream, name, maxBytes, tail, observe, cut)
		if err != nil {
			failed <- err
		}
		into <- readOutcome{text, err}
	}
	var stdoutReader, stderrReader io.Reader
	if stdout != nil {
		stdoutReader = stdout
	}
	if stderr != nil {
		stderrReader = stderr
	}
	go read(stdoutReader, "stdout", maxOutputBytes, false, outCh)
	go read(stderrReader, "stderr", stderrTailBytes, true, errCh)
	var out, errText *readOutcome
	awaitReaders := func() error {
		if out == nil {
			o := <-outCh
			out = &o
		}
		if errText == nil {
			o := <-errCh
			errText = &o
		}
		if out.err != nil {
			return out.err
		}
		return errText.err
	}
	var drain *time.Timer
	defer func() {
		if drain != nil {
			drain.Stop()
		}
		handle.Terminate()
		// A failure can leave a reader running, possibly on a pipe a
		// descendant keeps open; stop it so that every OnLine call precedes
		// the result.
		cut.abort()
		_ = awaitReaders()
		_, _ = handle.WaitForExit(nil)
	}()
	// A reader failure, such as an OnLine error, stops waiting for the exit.
	select {
	case <-handle.Settled():
	case err := <-failed:
		return CliCommandResult{}, err
	}
	outcome, err := handle.Done()
	if err != nil {
		return CliCommandResult{}, err
	}
	// A descendant that inherited the pipes can keep them open after the
	// exit, so reading stops drainAfterExit later.
	drain = time.AfterFunc(drainAfterExit, cut.abort)
	if err := awaitReaders(); err != nil {
		return CliCommandResult{}, err
	}
	if signal.Err() != nil {
		return CliCommandResult{}, context.Cause(signal)
	}
	if outcome.Signal != "" {
		return CliCommandResult{}, errors.New(e.CommandLine(args) + " exited with " + outcome.Signal)
	}
	if out.text.overflowed {
		return CliCommandResult{}, errors.New(e.CommandLine(args) + " output exceeded " + strconv.Itoa(maxOutputBytes) + " bytes")
	}
	return CliCommandResult{ExitCode: outcome.ExitCode, Stdout: out.text.text, Stderr: errText.text.text}, nil
}
