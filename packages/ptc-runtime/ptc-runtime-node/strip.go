// Go-only: host-side TypeScript erasure.
//
// DSH erases types in the host process with Node's
// `module.stripTypeScriptTypes` (execution.ts `stripTypeScript`, wrapped in
// environment.ts `quietRuntimeCall`). The Go host has no TypeScript parser,
// so it keeps one long-lived helper running the same Node API on the same
// user `node` that runs the programs. The helper only parses source; it never
// evaluates program code. Its replies carry the stripped JavaScript or the
// thrown error's message, exactly what DSH's `messageOf(error)` reports.

package ptcruntimenode

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"
)

const stripHelperSource = `const { stripTypeScriptTypes } = await import('node:module');
const { createInterface } = await import('node:readline');
const quiet = new Set([
  'vm.USE_MAIN_CONTEXT_DEFAULT_LOADER is an experimental feature and might change at any time',
  'stripTypeScriptTypes is an experimental feature and might change at any time',
]);
const emitWarning = process.emitWarning;
process.emitWarning = function (warning, ...rest) {
  const message = typeof warning === 'string' ? warning : warning instanceof Error ? warning.message : undefined;
  if (message !== undefined && quiet.has(message)) return;
  Reflect.apply(emitWarning, this, [warning, ...rest]);
};
const lines = createInterface({ input: process.stdin, crlfDelay: Infinity });
for await (const line of lines) {
  let reply;
  try { reply = { code: stripTypeScriptTypes(JSON.parse(line).source) } }
  catch (error) { reply = { error: error instanceof Error ? error.message : String(error) } }
  process.stdout.write(JSON.stringify(reply) + '\n');
}
`

// StripError is a TypeScript erasure failure (DSH: the error thrown by
// stripTypeScriptTypes); its message is the program-facing diagnostic.
type StripError struct{ Message string }

func (e *StripError) Error() string { return e.Message }

// stripReplyTimeout bounds one erasure round trip with the helper.
const stripReplyTimeout = 30 * time.Second

// typeStripper owns the helper process; requests are serialized.
type typeStripper struct {
	mu     sync.Mutex
	closed bool
	node   string
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
}

func (s *typeStripper) start(node string) error {
	cmd := exec.Command(node, "--input-type=module", "--eval", stripHelperSource)
	cmd.Env = startupEnvironment()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	s.node, s.cmd, s.stdin, s.stdout = node, cmd, stdin, bufio.NewReader(stdout)
	return nil
}

func (s *typeStripper) stopLocked() {
	if s.cmd == nil {
		return
	}
	_ = s.stdin.Close()
	if s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
	_ = s.cmd.Wait()
	s.cmd, s.stdin, s.stdout = nil, nil, nil
}

// Strip erases TypeScript with the helper on node. A *StripError reports a
// program diagnostic; other errors mean the helper could not run.
func (s *typeStripper) Strip(node, source string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", errors.New("ptc-runtime-node: type stripping after disposal")
	}
	request, err := json.Marshal(map[string]string{"source": source})
	if err != nil {
		return "", err
	}
	var last error
	for attempt := 0; attempt < 2; attempt++ {
		if s.cmd != nil && s.node != node {
			s.stopLocked()
		}
		if s.cmd == nil {
			if err := s.start(node); err != nil {
				return "", fmt.Errorf("%w: could not start the TypeScript eraser: %v", ErrNodeUnavailable, err)
			}
		}
		code, err := s.exchange(request)
		if err == nil {
			return code, nil
		}
		var strip *StripError
		if errors.As(err, &strip) {
			return "", err
		}
		last = err
		s.stopLocked()
	}
	return "", fmt.Errorf("%w: TypeScript eraser failed: %v", ErrNodeUnavailable, last)
}

func (s *typeStripper) exchange(request []byte) (string, error) {
	if _, err := s.stdin.Write(append(request, '\n')); err != nil {
		return "", err
	}
	// The reply is read under a bound: a helper that stops answering (a wedged
	// node process) would otherwise block here forever while holding s.mu, and
	// every later Strip in the process would queue behind it. A timeout returns
	// an error, which the caller already treats as "restart the helper".
	type read struct {
		line []byte
		err  error
	}
	reads := make(chan read, 1)
	go func() {
		line, err := s.stdout.ReadBytes('\n')
		reads <- read{line, err}
	}()
	var line []byte
	var err error
	select {
	case result := <-reads:
		line, err = result.line, result.err
	case <-time.After(stripReplyTimeout):
		return "", errors.New("TypeScript eraser did not reply")
	}
	if err != nil {
		return "", err
	}
	var reply struct {
		Code  *string `json:"code"`
		Error *string `json:"error"`
	}
	if err := json.Unmarshal(line, &reply); err != nil {
		return "", err
	}
	if reply.Error != nil {
		return "", &StripError{Message: *reply.Error}
	}
	if reply.Code == nil {
		return "", errors.New("invalid eraser reply")
	}
	return *reply.Code, nil
}

// Close stops the helper; later Strip calls fail.
func (s *typeStripper) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.stopLocked()
}
