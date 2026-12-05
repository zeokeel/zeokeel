// Go-only: host-side JavaScript syntax pre-check on the user's Node
// (PORTING.md §7, HANDOFF D9).
//
// DSH compiles a workflow script in the host process (`workflow-ptc`'s
// `assertBodyParses` calls `new vm.Script`), so an unparseable body is rejected
// before any runtime work starts. The Go host has no JavaScript parser, so the
// very same compilation runs on the same user `node` that runs the programs:
// one short-lived process, the program on stdin (never argv, never a temporary
// file), and one JSON reply carrying the engine's `String(error)`.
//
// The helper only parses: `new vm.Script` discards the script object and never
// evaluates it. Its stderr is discarded, so a parse failure cannot echo script
// text into any log.

package ptcruntimenode

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"time"

	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
)

// scriptSyntaxTimeout bounds one pre-check process; a cold `node` start is
// tens of milliseconds, so this only catches a wedged host.
const scriptSyntaxTimeout = 10 * time.Second

// scriptSyntaxReplyBytes bounds the helper's reply (a parse error is a line).
const scriptSyntaxReplyBytes = 64 << 10

// scriptSyntaxHelperSource is DSH's own compilation: `new vm.Script` of the
// program it is handed, with the line offset workflow-ptc applies so body line
// numbers are reported the way DSH reports them.
const scriptSyntaxHelperSource = `const vm = await import('node:vm');
const fs = await import('node:fs');
const request = JSON.parse(fs.readFileSync(0, 'utf8'));
let reply;
try {
  void new vm.Script(request.program, { filename: request.filename, lineOffset: -1 });
  reply = { parseError: null };
} catch (error) {
  reply = {
    parseError: {
      text: String(error),
      name: error instanceof Error ? error.name : 'Error',
      message: error instanceof Error ? error.message : String(error),
    },
  };
}
process.stdout.write(JSON.stringify(reply) + '\n');
`

// scriptSyntaxRequest is the helper's stdin document.
type scriptSyntaxRequest struct {
	Program  string `json:"program"`
	Filename string `json:"filename"`
}

// scriptSyntaxReply is the helper's stdout document.
type scriptSyntaxReply struct {
	ParseError *ptcruntime.ScriptParseError `json:"parseError"`
}

// CheckScriptSyntax compiles program with node exactly as DSH compiles it in
// the host process, without executing it. Nil means program parses; an error
// means the check could not run (ErrNodeUnavailable), never that program is
// invalid.
func CheckScriptSyntax(node, program, filename string) (*ptcruntime.ScriptParseError, error) {
	request, err := json.Marshal(scriptSyntaxRequest{Program: program, Filename: filename})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), scriptSyntaxTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, node, "--input-type=module", "--eval", scriptSyntaxHelperSource)
	command.Env = startupEnvironment()
	command.Stdin = bytes.NewReader(request)
	stdout, err := command.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("%w: the syntax check could not start: %v", ErrNodeUnavailable, err)
	}
	if err := command.Start(); err != nil {
		return nil, fmt.Errorf("%w: the syntax check could not start: %v", ErrNodeUnavailable, err)
	}
	reply, err := io.ReadAll(io.LimitReader(stdout, scriptSyntaxReplyBytes))
	if err != nil {
		_ = command.Wait()
		return nil, fmt.Errorf("%w: the syntax check produced no reply: %v", ErrNodeUnavailable, err)
	}
	if err := command.Wait(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%w: the syntax check timed out after %s", ErrNodeUnavailable, scriptSyntaxTimeout)
		}
		return nil, fmt.Errorf("%w: the syntax check could not run: %v", ErrNodeUnavailable, err)
	}
	var parsed scriptSyntaxReply
	if err := json.Unmarshal(reply, &parsed); err != nil {
		return nil, fmt.Errorf("%w: the syntax check returned no parse result", ErrNodeUnavailable)
	}
	return parsed.ParseError, nil
}

// CheckScriptSyntax implements ptcruntime.ScriptSyntaxChecker on this
// runtime's Node.
func (r *NodePtcRuntime) CheckScriptSyntax(program, filename string) (*ptcruntime.ScriptParseError, error) {
	node, err := r.locateNode()
	if err != nil {
		return nil, err
	}
	return CheckScriptSyntax(node, program, filename)
}

var _ ptcruntime.ScriptSyntaxChecker = (*NodePtcRuntime)(nil)
