// Port of DSH packages/client/product-analytics/src/environment-query.ts.
//
// Bounded, cancellable queries of fixed operating-system metadata commands.

package productanalytics

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"sync"
	"time"
)

// MissingReason is a fixed reason exposed instead of command output or raw errors.
type MissingReason string

// Missing reasons.
const (
	ReasonUnavailable  MissingReason = "unavailable"
	ReasonInvalidValue MissingReason = "invalid-value"
	ReasonQueryFailed  MissingReason = "query-failed"
	ReasonTimeout      MissingReason = "timeout"
	ReasonOutputLimit  MissingReason = "output-limit"
	ReasonUnsupported  MissingReason = "unsupported"
)

// QueryResult is successful stdout (Missing == "") or an isolated query failure.
type QueryResult struct {
	Stdout  string
	Missing MissingReason
}

// QueryOptions are the deployment limits and the owning analytics lifetime.
type QueryOptions struct {
	// TimeoutMillis is the maximum execution time of each query.
	TimeoutMillis int
	// MaxOutputBytes is the maximum bytes captured from either output stream.
	MaxOutputBytes int
	// Signal is the owner lifetime: cancellation kills the command and waits for it.
	Signal context.Context
}

// limitedBuffer captures output up to limit bytes and reports overflow once.
type limitedBuffer struct {
	mu       sync.Mutex
	buf      bytes.Buffer
	limit    int
	overflow func()
	exceeded bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.exceeded {
		return len(p), nil
	}
	if b.buf.Len()+len(p) > b.limit {
		b.exceeded = true
		b.buf.Write(p[:b.limit-b.buf.Len()])
		b.overflow()
		return len(p), nil
	}
	return b.buf.Write(p)
}

var errOutputLimit = errors.New("maxBuffer length exceeded")

// QueryEnvironment executes fixed argv without a shell; failures omit only
// dependent metadata. It returns stdout or a fixed failure reason, after the
// child exits.
func QueryEnvironment(command string, args []string, options QueryOptions) QueryResult {
	signal := options.Signal
	if signal == nil {
		signal = context.Background()
	}
	if signal.Err() != nil {
		return QueryResult{Missing: ReasonQueryFailed}
	}
	run, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	cmd := exec.Command(command, args...)
	hideWindow(cmd)
	stdout := &limitedBuffer{limit: options.MaxOutputBytes, overflow: func() { cancel(errOutputLimit) }}
	stderr := &limitedBuffer{limit: options.MaxOutputBytes, overflow: func() { cancel(errOutputLimit) }}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Start(); err != nil {
		// Synchronous OS spawn failures create no child; other queries remain owned.
		return QueryResult{Missing: ReasonQueryFailed}
	}
	stopSignal := context.AfterFunc(signal, func() { cancel(context.Cause(signal)) })
	defer stopSignal()
	timer := time.AfterFunc(time.Duration(options.TimeoutMillis)*time.Millisecond, func() { cancel(context.DeadlineExceeded) })
	defer timer.Stop()
	killed := make(chan struct{})
	go func() {
		select {
		case <-run.Done():
			_ = cmd.Process.Kill()
		case <-killed:
		}
	}()
	err := cmd.Wait()
	close(killed)
	cause := context.Cause(run)
	switch {
	case errors.Is(cause, errOutputLimit):
		return QueryResult{Missing: ReasonOutputLimit}
	case errors.Is(cause, context.DeadlineExceeded) && signal.Err() == nil:
		return QueryResult{Missing: ReasonTimeout}
	case cause != nil || err != nil:
		return QueryResult{Missing: ReasonQueryFailed}
	}
	return QueryResult{Stdout: stdout.buf.String()}
}

// nowMillis is `Date.now()`.
func nowMillis() int64 { return time.Now().UnixMilli() }
