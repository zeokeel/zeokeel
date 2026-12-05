// Port of DSH packages/experimental/liveshare/src/owner-gateway/cli.ts.
//
// Entry point for the owner gateway worker. DSH launches `lib/owner-gateway/
// cli.js` as a Node child process over an IPC channel; a Go host runs the same
// worker in-process (see tunnel_worker.go and PARITY.md deviation 12). The
// standalone form below keeps the entry point DSH has: it reads one JSON
// worker command per line on stdin and writes one JSON worker event per line on
// stdout, so a deployment or test can run the gateway as its own process.

package liveshare

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol"
)

// ErrGatewayRequiresIPC is what the standalone entry reports when it has no
// channel: DSH's `Liveshare gateway requires the owner worker IPC channel`.
var ErrGatewayRequiresIPC = errors.New("Liveshare gateway requires the owner worker IPC channel")

// Main runs the standalone gateway worker over stdin/stdout and returns the
// process exit code; a command-line entry calls it with `os.Exit(Main(...))`.
func Main(stdin io.Reader, stdout io.Writer) int {
	if stdin == nil || stdout == nil {
		fmt.Fprintln(os.Stderr, ErrGatewayRequiresIPC)
		return 1
	}
	RunGatewayWorker(newLineIPC(stdin, stdout), defaultWorkerLogger)
	return 0
}

// lineIPC is a WorkerIPC over one JSON-per-line stream pair.
type lineIPC struct {
	reader  *bufio.Reader
	writer  *bufio.Writer
	writeMu sync.Mutex
	closed  chan struct{}
	once    sync.Once
}

func newLineIPC(stdin io.Reader, stdout io.Writer) *lineIPC {
	return &lineIPC{reader: bufio.NewReader(stdin), writer: bufio.NewWriter(stdout), closed: make(chan struct{})}
}

// Recv reads one command line; a malformed line is refused like any other
// command the worker does not read.
func (l *lineIPC) Recv() (liveshareprotocol.TunnelWorkerCommand, bool) {
	for {
		line, err := l.reader.ReadBytes('\n')
		if err != nil && len(line) == 0 {
			l.once.Do(func() { close(l.closed) })
			return liveshareprotocol.TunnelWorkerCommand{}, false
		}
		var value any
		if json.Unmarshal(line, &value) != nil {
			fmt.Fprintln(os.Stderr, "[liveshare] worker refused one owner command")
			if err != nil {
				l.once.Do(func() { close(l.closed) })
				return liveshareprotocol.TunnelWorkerCommand{}, false
			}
			continue
		}
		command, ok := liveshareprotocol.ParseTunnelWorkerCommand(value)
		if !ok {
			fmt.Fprintln(os.Stderr, "[liveshare] worker refused one owner command")
			if err != nil {
				l.once.Do(func() { close(l.closed) })
				return liveshareprotocol.TunnelWorkerCommand{}, false
			}
			continue
		}
		return command, true
	}
}

// Send writes one event line.
func (l *lineIPC) Send(event liveshareprotocol.TunnelWorkerEvent) error {
	encoded, err := json.Marshal(event)
	if err != nil {
		return err
	}
	l.writeMu.Lock()
	defer l.writeMu.Unlock()
	if _, err := l.writer.Write(encoded); err != nil {
		return err
	}
	if err := l.writer.WriteByte('\n'); err != nil {
		return err
	}
	return l.writer.Flush()
}

// Disconnected reports the stream's end.
func (l *lineIPC) Disconnected() <-chan struct{} { return l.closed }
