// Port of DSH packages/client/ui-connector-account/src/index.ts.
//
// Connector account surfaces, Host half. CLI app plugins and MCP connectors
// register their accounts with `connectorAccounts`; the Plugins page follows
// every registered account through the `connectorAccounts` Remote and starts
// or cancels operations through it, so the browser never learns how an
// account connects.

package uiconnectoraccount

import (
	"context"
	"errors"
	"fmt"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
)

// ServiceName is the Cordis service key and the Remote namespace.
const ServiceName = "connectorAccounts"

// Key resolves the registry.
var Key = cordis.NewServiceKey[*ConnectorAccounts](ServiceName)

// Plugin is the Loader row: it provides the registry and its Remote methods.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return "ConnectorAccounts" }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	accounts, err := New(ctx)
	if err != nil {
		return err
	}
	if _, err := ctx.Provide(Key, accounts); err != nil {
		return err
	}
	_, err = gateway.Register(ctx, connectorAccountsMethods...)
	return err
}

type startArgs struct {
	Key       string `remote:"key"`
	Operation string `remote:"operation"`
}

type cancelArgs struct {
	Key string               `remote:"key"`
	ID  ConnectorOperationID `remote:"id"`
}

type registered struct {
	key          string
	registration ConnectorAccountRegistration
}

func (r *registered) entry() ConnectorAccountEntry {
	reg := r.registration
	view := reg.Source.Snapshot()
	entry := ConnectorAccountEntry{Key: reg.Key, PackageName: reg.PackageName, Copy: reg.Copy, Display: reg.Present(view)}
	if entry.Display.Buttons == nil {
		entry.Display.Buttons = []ConnectorAccountButton{}
	}
	if entry.Display.Notes == nil {
		entry.Display.Notes = []ConnectorAccountNote{}
	}
	if view.Operation != nil {
		entry.Operation = &EntryOperation{ID: view.Operation.ID, AuthorizationURL: view.Operation.AuthorizationURL}
	}
	if result := view.Result; result != nil {
		entry.Result = &EntryResult{ID: result.ID}
		if result.Outcome == "succeeded" {
			for _, candidate := range reg.Operations {
				if candidate.Kind == result.Kind {
					entry.Result.Notice = candidate.Notice
					break
				}
			}
		}
	}
	return entry
}

func (r *registered) start(operation string) (ConnectorOperationID, error) {
	for _, candidate := range r.registration.Operations {
		if candidate.Kind == operation {
			return r.registration.Source.Start(candidate.Kind)
		}
	}
	return "", fmt.Errorf("connectorAccounts: %s has no page operation %s", r.key, operation)
}

// ConnectorAccounts holds the registered accounts and serves them to the
// Plugins page.
type ConnectorAccounts struct {
	mu          sync.Mutex
	order       []string
	accounts    map[string]*registered
	listeners   map[*chan struct{}]bool
	subscribers int

	lifetime context.Context
	abort    context.CancelCauseFunc
}

// New creates the registry owned by ctx; unloading ends every stream.
func New(ctx cordis.Context) (*ConnectorAccounts, error) {
	lifetime, abort := context.WithCancelCause(context.Background())
	c := &ConnectorAccounts{accounts: map[string]*registered{}, listeners: map[*chan struct{}]bool{}, lifetime: lifetime, abort: abort}
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{func() { abort(errors.New("connectorAccounts: registry disposed")) }}
	}); err != nil {
		abort(err)
		return nil, err
	}
	return c, nil
}

// Register shows one account on the Plugins page for as long as the returned
// idempotent disposer has not run. It fails when another account already uses
// the key or the package.
func (c *ConnectorAccounts) Register(registration ConnectorAccountRegistration) (func(), error) {
	key, packageName := registration.Key, registration.PackageName
	c.mu.Lock()
	if _, exists := c.accounts[key]; exists {
		c.mu.Unlock()
		return nil, fmt.Errorf("connectorAccounts: %s is already registered", key)
	}
	if packageName != "" {
		for _, account := range c.accounts {
			if account.registration.PackageName == packageName {
				c.mu.Unlock()
				return nil, fmt.Errorf("connectorAccounts: %s already has an account", packageName)
			}
		}
	}
	account := &registered{key: key, registration: registration}
	c.accounts[key] = account
	c.order = append(c.order, key)
	following := c.subscribers > 0
	c.mu.Unlock()
	stop := registration.Source.Observe(c.changed)
	// A page that already follows the accounts checks a newly registered one,
	// as it checks each account it subscribes to.
	if following {
		registration.Source.Refresh()
	}
	c.changed()
	var once sync.Once
	return func() {
		once.Do(func() {
			stop()
			c.mu.Lock()
			if c.accounts[key] == account {
				delete(c.accounts, key)
				for i, name := range c.order {
					if name == key {
						c.order = append(c.order[:i:i], c.order[i+1:]...)
						break
					}
				}
			}
			c.mu.Unlock()
			c.changed()
		})
	}, nil
}

func (c *ConnectorAccounts) snapshot() []*registered {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]*registered, 0, len(c.order))
	for _, key := range c.order {
		out = append(out, c.accounts[key])
	}
	return out
}

// Watch follows every registered account; each new subscriber starts a check
// of each account that runs no operation. It yields the current accounts,
// then each changed set, coalescing changes that arrive before the next read,
// until signal or the registry ends.
func (c *ConnectorAccounts) Watch(signal context.Context, yield func(ConnectorAccountsView) error) error {
	if signal == nil {
		signal = context.Background()
	}
	wake := make(chan struct{}, 1)
	wake <- struct{}{}
	c.mu.Lock()
	c.listeners[&wake] = true
	c.subscribers++
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.subscribers--
		delete(c.listeners, &wake)
		c.mu.Unlock()
	}()
	for _, account := range c.snapshot() {
		account.registration.Source.Refresh()
	}
	for {
		select {
		case <-signal.Done():
			return nil
		case <-c.lifetime.Done():
			return nil
		case <-wake:
		}
		if signal.Err() != nil || c.lifetime.Err() != nil {
			return nil
		}
		accounts := c.snapshot()
		view := ConnectorAccountsView{Accounts: make([]ConnectorAccountEntry, 0, len(accounts))}
		for _, account := range accounts {
			view.Accounts = append(view.Accounts, account.entry())
		}
		if err := yield(view); err != nil {
			return err
		}
	}
}

// Start starts one of the operations the account registered as page actions,
// returning the operation identity once the account's source has started it.
func (c *ConnectorAccounts) Start(key, operation string) (ConnectorOperationID, error) {
	account, err := c.account(key)
	if err != nil {
		return "", err
	}
	return account.start(operation)
}

// Cancel cancels one operation while its phase is cancellable, and waits for
// it to settle.
func (c *ConnectorAccounts) Cancel(key string, id ConnectorOperationID) error {
	account, err := c.account(key)
	if err != nil {
		return err
	}
	return account.registration.Source.Cancel(id)
}

func (c *ConnectorAccounts) account(key string) (*registered, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	account, ok := c.accounts[key]
	if !ok {
		return nil, fmt.Errorf("connectorAccounts: %s is not registered", key)
	}
	return account, nil
}

func (c *ConnectorAccounts) changed() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for wake := range c.listeners {
		select {
		case *wake <- struct{}{}:
		default:
		}
	}
}

// connectorAccountsOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func connectorAccountsOf(inv *gateway.Invocation) *ConnectorAccounts {
	return gateway.MustReceiver[*ConnectorAccounts](inv)
}

// connectorAccountsMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var connectorAccountsMethods = []gateway.Method{
	gateway.Stream(ServiceName, "watch", func(inv *gateway.Invocation, _ struct{}, yield func(ConnectorAccountsView) error) error {
		return connectorAccountsOf(inv).Watch(inv.Signal, yield)
	}, gateway.WithService(ServiceName), gateway.WithCancellation()),
	gateway.Unary(ServiceName, "start", func(inv *gateway.Invocation, args startArgs) (ConnectorOperationID, error) {
		return connectorAccountsOf(inv).Start(args.Key, args.Operation)
	}, gateway.WithService(ServiceName)),
	gateway.Unary(ServiceName, "cancel", func(inv *gateway.Invocation, args cancelArgs) (gateway.Void, error) {
		return gateway.Void{}, connectorAccountsOf(inv).Cancel(args.Key, args.ID)
	}, gateway.WithService(ServiceName)),
}

func init() { gateway.Declare(PackageName, connectorAccountsMethods...) }
