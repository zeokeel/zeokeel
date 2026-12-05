// Port of DSH packages/credentials/authorization/src/index.ts.
//
// The authorization capability seam (`ctx.authorization`): obtaining a
// credential nobody can supply from configuration alone. The seam owns the
// conversation and the lifecycle; it never owns the protocol. A plugin that
// knows how to obtain its own credential registers a flow keyed by the
// CredentialKey that flow writes.

package authorization

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// ServiceName is the DSH service name.
const ServiceName = "authorization"

// Key is the service key of the seam.
var Key = cordis.NewServiceKey[*AuthorizationService](ServiceName)

// EventSettled fires (key, settlement) after one attempt finished and
// released its key, for every terminal outcome including `failed`.
const EventSettled = "authorization/settled"

// AuthorizationError is the stable error taxonomy for authorization failures.
type AuthorizationError struct {
	*dsherror.HarnessError
}

// NewAuthorizationError constructs an AuthorizationError.
func NewAuthorizationError(message, code string, cause error) *AuthorizationError {
	return &AuthorizationError{dsherror.Named("AuthorizationError", message, code, cause)}
}

// DefaultDeclinedMessage is AuthorizationDeclinedError's default message.
const DefaultDeclinedMessage = "the authorization prompt was declined"

// AuthorizationDeclinedError is the rejection an interaction's Prompt uses to
// say the human declined, rather than that the surface broke. Only a human's
// "no" may use it: a prompt withdrawn by its own signal must fail otherwise.
type AuthorizationDeclinedError struct {
	*AuthorizationError
}

// NewAuthorizationDeclinedError constructs a decline ("" = default message).
func NewAuthorizationDeclinedError(message string) *AuthorizationDeclinedError {
	if message == "" {
		message = DefaultDeclinedMessage
	}
	err := NewAuthorizationError(message, "DECLINED", nil)
	err.Name = "AuthorizationDeclinedError"
	return &AuthorizationDeclinedError{err}
}

// AuthorizationSession is what a running flow is given to talk to the
// human; every member is scoped to one attempt.
type AuthorizationSession interface {
	// Method is the method id the caller picked, always one the flow declared.
	Method() string
	// Signal is cancelled when the caller withdraws or Cancel is called.
	Signal() context.Context
	// Commit commits a record while rejecting cancelled attempts. Once
	// admitted, cancellation waits for completion.
	Commit(record credentials.CredentialRecord) error
	// Notify reports progress. Fire-and-forget: a surface that cannot render
	// a notice must not stall the flow.
	Notify(notice AuthorizationNotice)
	// Prompt asks the human a question; it fails when the human declines or
	// the prompt's own signal withdraws it.
	Prompt(prompt AuthorizationPrompt) (string, error)
}

// AuthorizationFlow is a plugin's knowledge of how to obtain one credential.
// Run returning nil means the record for Key was committed through the
// credentials service during that run, which the seam confirms.
type AuthorizationFlow struct {
	// Key is the credential record this flow writes.
	Key credentials.CredentialKey
	// Label is the user-facing name of what is being authorized.
	Label string
	// Methods are offered most preferred first; must be non-empty.
	Methods []AuthorizationMethod
	// Run runs one attempt to obtain and commit the credential.
	Run func(session AuthorizationSession) error
}

// AuthorizationInteraction is the surface half of one attempt, supplied with
// the request.
type AuthorizationInteraction interface {
	// Notify renders a notice from the running flow.
	Notify(notice AuthorizationNotice)
	// Prompt puts a question to the human and waits. A decline fails with
	// *AuthorizationDeclinedError; anything else reads as the surface failing.
	Prompt(prompt AuthorizationPrompt) (string, error)
}

// AuthorizationRequest is one request to authorize a key.
type AuthorizationRequest struct {
	// Key is the credential record to authorize.
	Key credentials.CredentialKey
	// Method names one of the flow's methods ("" = the flow's first).
	Method string
	// Interaction renders this attempt's notices and prompts.
	Interaction AuthorizationInteraction
	// Signal withdraws the whole attempt (nil = never).
	Signal context.Context
}

type inFlight struct {
	signal     context.Context
	abort      context.CancelCauseFunc
	committing bool
}

type flowEntry struct {
	flow  AuthorizationFlow
	token *int
}

// AuthorizationService is `ctx.authorization`: a registry of
// credential-obtaining flows, one attempt at a time per key.
type AuthorizationService struct {
	ctx cordis.Context

	mu      sync.Mutex
	flows   []flowEntry
	running map[credentials.CredentialKey]*inFlight
}

// NewAuthorizationService constructs the service for ctx.
func NewAuthorizationService(ctx cordis.Context) *AuthorizationService {
	return &AuthorizationService{ctx: ctx, running: map[credentials.CredentialKey]*inFlight{}}
}

// Name implements the service's name.
func (*AuthorizationService) Name() string { return ServiceName }

func (s *AuthorizationService) find(key credentials.CredentialKey) int {
	for i, entry := range s.flows {
		if entry.flow.Key == key {
			return i
		}
	}
	return -1
}

// RegisterFlow offers a way to obtain one credential, owned by the caller's
// ctx. One flow per key; disposal withdraws the flow and cancels its running
// attempt. Fails with AuthorizationError DUPLICATE_FLOW.
func (s *AuthorizationService) RegisterFlow(ctx cordis.Context, flow AuthorizationFlow) (func(), error) {
	flow.Methods = append([]AuthorizationMethod(nil), flow.Methods...)
	token := new(int)
	var failure error
	disposer, err := ctx.EffectLabeled("authorization.registerFlow()", func() cordis.Effect {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.find(flow.Key) >= 0 {
			failure = NewAuthorizationError(fmt.Sprintf("an authorization flow for \"%s\" is already registered", flow.Key), "DUPLICATE_FLOW", nil)
			return nil
		}
		s.flows = append(s.flows, flowEntry{flow, token})
		return cordis.Effect{cordis.CleanupOf(func() {
			s.mu.Lock()
			if i := s.find(flow.Key); i >= 0 && s.flows[i].token == token {
				s.flows = append(s.flows[:i:i], s.flows[i+1:]...)
			}
			s.mu.Unlock()
			// A flow leaving mid-attempt takes its attempt with it.
			s.Cancel(flow.Key)
		})}
	})
	if err != nil {
		return nil, err
	}
	if failure != nil {
		disposer.Dispose()
		return nil, failure
	}
	return func() { disposer.Dispose() }, nil
}

// List returns every registered flow, in registration order.
func (s *AuthorizationService) List() []AuthorizationEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]AuthorizationEntry, 0, len(s.flows))
	for _, entry := range s.flows {
		out = append(out, s.entry(entry.flow))
	}
	return out
}

// Describe returns one registered flow.
func (s *AuthorizationService) Describe(key credentials.CredentialKey) (AuthorizationEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.find(key); i >= 0 {
		return s.entry(s.flows[i].flow), true
	}
	return AuthorizationEntry{}, false
}

func (s *AuthorizationService) entry(flow AuthorizationFlow) AuthorizationEntry {
	_, busy := s.running[flow.Key]
	return AuthorizationEntry{Key: flow.Key, Label: flow.Label, Methods: append([]AuthorizationMethod{}, flow.Methods...), InFlight: busy}
}

// Cancel withdraws the attempt running for key, if any (unless its commit
// was already admitted).
func (s *AuthorizationService) Cancel(key credentials.CredentialKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if running := s.running[key]; running != nil && !running.committing {
		running.abort(context.Canceled)
	}
}

// Begin runs one attempt to authorize a key and reports how it ended:
// `authorized` once the flow's record is committed during this attempt and
// observed, `cancelled` when the human declined or the caller withdrew.
// Fails with AuthorizationError NO_FLOW, UNKNOWN_METHOD, ALREADY_IN_FLIGHT,
// or NOT_COMMITTED, or with the flow's own failure.
func (s *AuthorizationService) Begin(request AuthorizationRequest) (AuthorizationOutcome, error) {
	key := request.Key
	s.mu.Lock()
	i := s.find(key)
	if i < 0 {
		s.mu.Unlock()
		return AuthorizationOutcome{}, NewAuthorizationError(fmt.Sprintf("no authorization flow is registered for \"%s\"", key), "NO_FLOW", nil)
	}
	flow := s.flows[i].flow
	method := request.Method
	if method == "" && len(flow.Methods) > 0 {
		method = flow.Methods[0].ID
	}
	offered := false
	for _, candidate := range flow.Methods {
		offered = offered || candidate.ID == method
	}
	if !offered {
		s.mu.Unlock()
		return AuthorizationOutcome{}, NewAuthorizationError(fmt.Sprintf("authorization flow for \"%s\" offers no method \"%s\"", key, method), "UNKNOWN_METHOD", nil)
	}
	if _, busy := s.running[key]; busy {
		s.mu.Unlock()
		return AuthorizationOutcome{}, NewAuthorizationError(fmt.Sprintf("an authorization attempt for \"%s\" is already running", key), "ALREADY_IN_FLIGHT", nil)
	}
	// Withdrawn before it began: never claim the slot and never run the flow.
	if request.Signal != nil && request.Signal.Err() != nil {
		s.mu.Unlock()
		return AuthorizationOutcome{Status: StatusCancelled}, nil
	}
	signal, abort := context.WithCancelCause(context.Background())
	attempt := &inFlight{signal: signal, abort: abort}
	s.running[key] = attempt
	s.mu.Unlock()
	if request.Signal != nil {
		stop := context.AfterFunc(request.Signal, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.running[key] == attempt && !attempt.committing {
				abort(context.Cause(request.Signal))
			}
		})
		defer stop()
	}
	settlement := SettlementFailed
	defer func() {
		s.mu.Lock()
		if s.running[key] == attempt {
			delete(s.running, key)
		}
		s.mu.Unlock()
		// After the slot is released, so a listener that starts the next
		// attempt is not refused by the one that just finished.
		s.settle(key, settlement)
	}()
	outcome, err := s.attempt(flow, method, attempt, request.Interaction)
	if err == nil {
		settlement = outcome.Status
	}
	return outcome, err
}

// settle fans `authorization/settled` out; listener failures are contained
// by the kernel's emit and never change the finished attempt's outcome.
func (s *AuthorizationService) settle(key credentials.CredentialKey, settlement AuthorizationSettlement) {
	defer func() {
		if recovered := recover(); recovered != nil {
			s.ctx.Logger().Warn(fmt.Sprintf("authorization: an authorization/settled listener for \"%s\" failed", key), nil)
			s.ctx.Logger().Warn(fmt.Sprint(recovered), nil)
		}
	}()
	s.ctx.Emit(EventSettled, key, settlement)
}

// session is one attempt's AuthorizationSession.
type session struct {
	service     *AuthorizationService
	key         credentials.CredentialKey
	method      string
	attempt     *inFlight
	interaction AuthorizationInteraction
	declined    *atomic.Bool
}

func (x *session) Method() string          { return x.method }
func (x *session) Signal() context.Context { return x.attempt.signal }

func (x *session) Commit(record credentials.CredentialRecord) error {
	s := x.service
	s.mu.Lock()
	if x.attempt.signal.Err() != nil {
		s.mu.Unlock()
		return context.Cause(x.attempt.signal)
	}
	if s.running[x.key] != x.attempt {
		s.mu.Unlock()
		return NewAuthorizationError("authorization attempt is no longer active", "CANCELLED", nil)
	}
	x.attempt.committing = true
	s.mu.Unlock()
	store, ok := cordis.Get(s.ctx, credentials.Key)
	if !ok {
		return errors.New("authorization: the credentials service is not available")
	}
	_, err := store.ModifyRecord(x.key, func(*credentials.CredentialRecord) (*credentials.CredentialRecord, error) {
		return &record, nil
	})
	return err
}

func (x *session) Notify(notice AuthorizationNotice) {
	defer func() {
		if recovered := recover(); recovered != nil {
			// A surface that cannot render a notice loses the notice, never
			// the attempt.
			x.service.ctx.Logger().Warn("authorization: the interaction surface failed to render a notice", nil)
			x.service.ctx.Logger().Warn(fmt.Sprint(recovered), nil)
		}
	}()
	x.interaction.Notify(notice)
}

func (x *session) Prompt(prompt AuthorizationPrompt) (answer string, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = panicError(recovered)
		}
		var declined *AuthorizationDeclinedError
		if err != nil && errors.As(err, &declined) {
			x.declined.Store(true)
		}
	}()
	return x.interaction.Prompt(prompt)
}

// PanicError is a flow or surface panic contained as a failure.
type PanicError struct{ Value any }

func (e *PanicError) Error() string { return fmt.Sprint(e.Value) }

func panicError(recovered any) error {
	if err, ok := recovered.(error); ok {
		return err
	}
	return &PanicError{recovered}
}

// attempt runs the flow, then holds it to its half of the commit contract.
func (s *AuthorizationService) attempt(flow AuthorizationFlow, method string, attempt *inFlight, interaction AuthorizationInteraction) (AuthorizationOutcome, error) {
	var declined, committed atomic.Bool
	unwatch, err := s.ctx.On(credentials.EventRecordUpdated, func(args []cordis.Value) cordis.EventResult {
		if len(args) > 0 && fmt.Sprint(args[0]) == string(flow.Key) {
			committed.Store(true)
		}
		return cordis.Continue()
	})
	if err != nil {
		return AuthorizationOutcome{}, err
	}
	defer unwatch.Dispose()
	current := &session{service: s, key: flow.Key, method: method, attempt: attempt, interaction: interaction, declined: &declined}
	result := make(chan error, 1)
	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				result <- panicError(recovered)
			}
		}()
		result <- flow.Run(current)
	}()
	var runErr error
	select {
	case runErr = <-result:
	case <-attempt.signal.Done():
		select {
		case runErr = <-result:
		default:
			// Withdrawal settles the attempt whether or not the flow reacts;
			// the orphaned run finishes on its own and nothing waits on it.
			go func() {
				if <-result != nil {
					s.ctx.Logger().Debug("authorization: withdrawn flow failed after the fact", nil)
				}
			}()
			return AuthorizationOutcome{Status: StatusCancelled}, nil
		}
	}
	if runErr != nil {
		// A withdrawn attempt and a declined prompt are outcomes, not failures.
		if attempt.signal.Err() != nil || declined.Load() {
			return AuthorizationOutcome{Status: StatusCancelled}, nil
		}
		return AuthorizationOutcome{}, runErr
	}
	if !committed.Load() {
		return AuthorizationOutcome{}, NewAuthorizationError(fmt.Sprintf("authorization flow for \"%s\" resolved without committing a credential record in this attempt", flow.Key), "NOT_COMMITTED", nil)
	}
	store, ok := cordis.Get(s.ctx, credentials.Key)
	if !ok {
		return AuthorizationOutcome{}, errors.New("authorization: the credentials service is not available")
	}
	stored, err := store.DescribeRecord(flow.Key)
	if err != nil {
		return AuthorizationOutcome{}, err
	}
	if !stored.Configured {
		return AuthorizationOutcome{}, NewAuthorizationError(fmt.Sprintf("authorization flow for \"%s\" deleted its credential record instead of committing one", flow.Key), "NOT_COMMITTED", nil)
	}
	return AuthorizationOutcome{Status: StatusAuthorized}, nil
}

// Plugin mounts the `authorization` service (DSH default export
// AuthorizationService, inject ['credentials']).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return PackageName }

// Inject declares the required credentials service.
func (Plugin) Inject() []string { return []string{credentials.ServiceName} }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(Key, NewAuthorizationService(ctx))
	return err
}
