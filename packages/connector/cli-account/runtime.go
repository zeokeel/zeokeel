// Port of DSH packages/connector/cli-account/src/runtime.ts.
//
// One CLI plugin's account operations: one at a time, Host-owned, with a
// credential-free view that observers reread after each change.

package cliaccount

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	uica "github.com/zeokeel/zeokeel/packages/client/ui-connector-account"
	"github.com/zeokeel/zeokeel/packages/util/crypto"
	pmi "github.com/zeokeel/zeokeel/packages/util/plugin-market-index"
)

// CliAccountRuntimeOptions are the registration fields the runtime reads, and
// the executor and logger it works through.
type CliAccountRuntimeOptions struct {
	Name               string
	Account            any
	Check              string
	Cancellable        []string
	AuthorizationHosts []string
	Perform            func(kind string, control CliOperationControl, signal context.Context) error
	// Executor is what the runtime runs commands with and disposes with itself.
	Executor *CliCommandExecutor
	Logger   *cordis.Logger
}

// FailureDetails lists the last command of a failed operation as the
// diagnostic items a Plugins page failure shows after the plugin's guidance:
// the command, then its exit code when it has one, such as `login` and
// `exit 3`; untranslated.
func FailureDetails(failure CliCommandFailure) []string {
	if failure.ExitCode == nil {
		return []string{failure.Command}
	}
	return []string{failure.Command, "exit " + strconv.Itoa(*failure.ExitCode)}
}

type operation struct {
	id               uica.ConnectorOperationID
	kind             string
	signal           context.Context
	abort            context.CancelCauseFunc
	phase            string
	authorizationURL string
	failure          *CliCommandFailure
	done             chan struct{}
}

func (o *operation) cancellable(set map[string]bool) bool { return set[o.phase] }

func (o *operation) view(set map[string]bool) *uica.ConnectorOperation {
	return &uica.ConnectorOperation{ID: o.id, Kind: o.kind, Phase: o.phase, Cancellable: o.cancellable(set), AuthorizationURL: o.authorizationURL}
}

type listener struct{ notify func() }

// CliAccountRuntime runs at most one account operation at a time; observers
// see it without owning it, and the Service registers it as the plugin's
// Plugins page account source. A failed operation logs and returns only its
// last command and that command's exit code, because errors and native
// output may contain credentials.
type CliAccountRuntime struct {
	options     CliAccountRuntimeOptions
	cancellable map[string]bool
	lifetime    context.Context
	end         context.CancelCauseFunc

	mu        sync.Mutex
	account   any
	active    *operation
	result    *uica.ConnectorOperationResult
	listeners []*listener
}

var _ uica.ConnectorAccountSource = (*CliAccountRuntime)(nil)

// NewCliAccountRuntime builds the runtime from the plugin's registration
// fields, executor, and logger.
func NewCliAccountRuntime(options CliAccountRuntimeOptions) *CliAccountRuntime {
	lifetime, end := context.WithCancelCause(context.Background())
	set := map[string]bool{}
	for _, phase := range options.Cancellable {
		set[phase] = true
	}
	return &CliAccountRuntime{options: options, cancellable: set, lifetime: lifetime, end: end, account: options.Account}
}

// Publish replaces the account the view reports and notifies subscribers.
func (r *CliAccountRuntime) Publish(account any) {
	r.mu.Lock()
	r.account = account
	r.mu.Unlock()
	r.changed()
}

// Snapshot reads the account, the active operation, and the last result.
func (r *CliAccountRuntime) Snapshot() CliAccountView {
	r.mu.Lock()
	defer r.mu.Unlock()
	view := CliAccountView{Account: r.account}
	if r.active != nil {
		view.Operation = r.active.view(r.cancellable)
	}
	if r.result != nil {
		result := *r.result
		view.Result = &result
	}
	return view
}

// Start starts one operation and returns its identity. It fails while
// another operation runs, or after disposal. The operation body runs on its
// own goroutine.
func (r *CliAccountRuntime) Start(kind string) (uica.ConnectorOperationID, error) {
	r.mu.Lock()
	if r.lifetime.Err() != nil {
		r.mu.Unlock()
		return "", context.Cause(r.lifetime)
	}
	if r.active != nil {
		r.mu.Unlock()
		return "", errors.New(r.options.Name + ": another account operation is in progress")
	}
	signal, abort := context.WithCancelCause(context.Background())
	op := &operation{id: uica.ConnectorOperationID(crypto.RandomUUID()), kind: kind, signal: signal, abort: abort, phase: "checking", done: make(chan struct{})}
	r.active = op
	r.result = nil
	r.mu.Unlock()
	go r.execute(op)
	r.changed()
	return op.id, nil
}

// Refresh starts a check unless an operation already runs or the runtime is disposed.
func (r *CliAccountRuntime) Refresh() {
	r.mu.Lock()
	idle := r.active == nil && r.lifetime.Err() == nil
	r.mu.Unlock()
	if idle {
		_, _ = r.Start(r.options.Check)
	}
}

// Cancel cancels the named operation if its current phase is cancellable and
// waits for it to settle; a finished operation or a phase that is not
// cancellable is ignored.
func (r *CliAccountRuntime) Cancel(id uica.ConnectorOperationID) error {
	r.mu.Lock()
	op := r.active
	if op == nil || op.id != id || !op.cancellable(r.cancellable) {
		r.mu.Unlock()
		return nil
	}
	r.interruptLocked(op)
	r.mu.Unlock()
	r.changed()
	<-op.done
	return nil
}

// Observe calls listener after each change of the view, without starting a
// check. A panic a listener raises is logged and stops neither the other
// listeners nor the change. It returns a disposer that stops the calls.
func (r *CliAccountRuntime) Observe(notify func()) func() {
	entry := &listener{notify: notify}
	r.mu.Lock()
	r.listeners = append(r.listeners, entry)
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		for i, l := range r.listeners {
			if l == entry {
				r.listeners = append(r.listeners[:i:i], r.listeners[i+1:]...)
				return
			}
		}
	}
}

// Dispose refuses new work, cancels the active operation, waits for it, and
// disposes the executor; it returns after account work and owned processes stop.
func (r *CliAccountRuntime) Dispose() {
	defer r.options.Executor.Dispose()
	r.mu.Lock()
	r.end(errors.New(r.options.Name + ": plugin disposed"))
	op := r.active
	if op != nil {
		r.interruptLocked(op)
	}
	r.mu.Unlock()
	if op != nil {
		r.changed()
		<-op.done
	}
}

func (r *CliAccountRuntime) changed() {
	r.mu.Lock()
	listeners := append([]*listener(nil), r.listeners...)
	r.mu.Unlock()
	for _, l := range listeners {
		r.notify(l)
	}
}

func (r *CliAccountRuntime) notify(l *listener) {
	defer func() {
		if failure := recover(); failure != nil && r.options.Logger != nil {
			r.options.Logger.Error(r.options.Name+": account observer failed", map[string]any{"error": failure})
		}
	}()
	l.notify()
}

func (r *CliAccountRuntime) interruptLocked(op *operation) {
	op.abort(errors.New(r.options.Name + ": account operation cancelled"))
	op.phase = "cancelling"
	op.authorizationURL = ""
}

type control struct {
	runtime *CliAccountRuntime
	op      *operation
}

func (c control) Stage(phase string) error {
	return c.runtime.stage(c.op, phase)
}
func (c control) Offer(value string) bool { return c.runtime.offer(c.op, value) }
func (c control) Run(command string, args []string, signal context.Context, options *CliRunOptions) (CliCommandResult, error) {
	return c.runtime.run(c.op, command, args, signal, options)
}
func (c control) Publish(account any) { c.runtime.Publish(account) }

func (r *CliAccountRuntime) execute(op *operation) {
	defer close(op.done)
	outcome := "succeeded"
	var failure *CliCommandFailure
	signal, release := anySignal(op.signal, r.lifetime)
	defer release()
	err := func() (err error) {
		defer func() {
			if p := recover(); p != nil {
				err = errors.New("account operation panicked")
			}
		}()
		return r.options.Perform(op.kind, control{runtime: r, op: op}, signal)
	}()
	r.mu.Lock()
	if err != nil {
		// Errors and native output may contain credentials; report only the
		// last command and its exit code.
		if op.signal.Err() != nil {
			outcome = "cancelled"
		} else {
			outcome = "failed"
			failure = op.failure
			fields := map[string]any{"id": string(op.id), "kind": op.kind, "phase": op.phase}
			if failure != nil {
				fields["command"] = failure.Command
				if failure.ExitCode == nil {
					fields["exitCode"] = nil
				} else {
					fields["exitCode"] = *failure.ExitCode
				}
			}
			if r.options.Logger != nil {
				defer r.options.Logger.Error(r.options.Name+": account operation failed", fields)
			}
		}
	}
	r.active = nil
	r.result = &uica.ConnectorOperationResult{ID: op.id, Kind: op.kind, Outcome: outcome}
	if failure != nil {
		r.result.Failure = *failure
	}
	r.mu.Unlock()
	r.changed()
}

func (r *CliAccountRuntime) run(op *operation, command string, args []string, signal context.Context, options *CliRunOptions) (CliCommandResult, error) {
	r.mu.Lock()
	op.failure = &CliCommandFailure{Command: command}
	r.mu.Unlock()
	result, err := r.options.Executor.Run(args, signal, options)
	if err != nil {
		return result, err
	}
	r.mu.Lock()
	op.failure = &CliCommandFailure{Command: command, ExitCode: result.ExitCode}
	r.mu.Unlock()
	return result, nil
}

func (r *CliAccountRuntime) stage(op *operation, phase string) error {
	r.mu.Lock()
	if op.signal.Err() != nil {
		r.mu.Unlock()
		return context.Cause(op.signal)
	}
	op.phase = phase
	op.authorizationURL = ""
	r.mu.Unlock()
	r.changed()
	return nil
}

// trustedLink parses value as DSH's `new URL(value)` does — WHATWG parsing,
// including UTS #46 IDNA for the hostname, which is what the trust check
// compares — and returns its `href` when it is an HTTPS link on one of hosts
// (or a subdomain) without credentials.
func trustedLink(value string, hosts []string) (string, bool) {
	parsed, ok := pmi.ParseWHATWGURL(value)
	if !ok || parsed.Protocol() != "https:" || parsed.Username() != "" || parsed.Password() != "" {
		return "", false
	}
	// DSH compares normalized `url.hostname` (lowercase ASCII, IDN in
	// punycode) with each configured host as written.
	hostname := parsed.Hostname()
	trusted := false
	for _, host := range hosts {
		if hostname == host || strings.HasSuffix(hostname, "."+host) {
			trusted = true
			break
		}
	}
	if !trusted {
		return "", false
	}
	return parsed.Href(), true
}

func (r *CliAccountRuntime) offer(op *operation, value string) bool {
	if op.signal.Err() != nil {
		return false
	}
	href, ok := trustedLink(value, r.options.AuthorizationHosts)
	if !ok {
		return false
	}
	r.mu.Lock()
	if op.signal.Err() != nil {
		r.mu.Unlock()
		return false
	}
	op.authorizationURL = href
	r.mu.Unlock()
	r.changed()
	return true
}
