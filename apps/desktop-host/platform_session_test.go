// Port of DSH apps/desktop-host/tests/platform-session.spec.ts.
//
// The reference spec drives real Cordis service lifetimes; here the provider
// lifetime is exercised through PublishPlatformSessions with an account double,
// which is the loop that spec observes: publish the current session on every
// update, clear it when the lifetime ends, and never publish a credential read
// that completed during disposal.

package desktophost

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	deepseekaccount "github.com/zeokeel/zeokeel/packages/account/deepseek-account"
)

// accountDouble is one account provider lifetime.
type accountDouble struct {
	mu       sync.Mutex
	token    string
	failRead bool
	requests chan struct{}
	// ended is closed by the test to end the subscription.
	ended chan struct{}
	// finished is closed when Watch returns.
	finished chan struct{}
}

// newAccount returns an account publishing token until ended.
func newAccount(token string) *accountDouble {
	return &accountDouble{token: token, requests: make(chan struct{}, 8), ended: make(chan struct{}), finished: make(chan struct{})}
}

// GetPlatformSession implements PlatformAccount.
func (a *accountDouble) GetPlatformSession() (*deepseekaccount.PlatformSession, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.failRead {
		return nil, errors.New("credential read failed")
	}
	return &deepseekaccount.PlatformSession{Origin: "https://platform.example", Token: a.token}, nil
}

// Watch implements PlatformAccount.
func (a *accountDouble) Watch(ctx context.Context, includeIdentityChanges bool, yield func(deepseekaccount.AccountUpdate) error) error {
	defer close(a.finished)
	if !includeIdentityChanges {
		return errors.New("identity changes must be requested")
	}
	// The initial snapshot, then wait for the test to end the stream.
	if err := yield(deepseekaccount.AccountUpdate{}); err != nil {
		return err
	}
	select {
	case <-a.ended:
	case <-ctx.Done():
	}
	return nil
}

// publisher records the published sessions.
type publisher struct {
	mu       sync.Mutex
	sessions []*deepseekaccount.PlatformSession
	updated  chan struct{}
}

// newPublisher returns a publisher with a buffered update signal.
func newPublisher() *publisher {
	return &publisher{updated: make(chan struct{}, 16)}
}

// publish records one session and signals the test.
func (p *publisher) publish(session *deepseekaccount.PlatformSession) {
	p.mu.Lock()
	p.sessions = append(p.sessions, session)
	p.mu.Unlock()
	select {
	case p.updated <- struct{}{}:
	default:
	}
}

// last returns the most recent published session.
func (p *publisher) last() *deepseekaccount.PlatformSession {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.sessions) == 0 {
		return nil
	}
	return p.sessions[len(p.sessions)-1]
}

// count reports how many sessions were published.
func (p *publisher) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.sessions)
}

// all returns every published session.
func (p *publisher) all() []*deepseekaccount.PlatformSession {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]*deepseekaccount.PlatformSession(nil), p.sessions...)
}

func TestPublishPlatformSessionsPublishesAndClears(t *testing.T) {
	account := newAccount("test")
	out := newPublisher()
	stop := PublishPlatformSessions(account, out.publish, nil)
	select {
	case <-out.updated:
	case <-time.After(5 * time.Second):
		t.Fatal("the initial session was never published")
	}
	if out.last() == nil || out.last().Token != "test" {
		t.Fatalf("published = %+v; want the current token", out.last())
	}
	stop()
	if out.last() != nil {
		t.Fatalf("published after stop = %+v; want a cleared session", out.last())
	}
	select {
	case <-account.finished:
	case <-time.After(5 * time.Second):
		t.Fatal("the subscription did not finish after stop")
	}
}

func TestPublishPlatformSessionsClearsWhenTheStreamEnds(t *testing.T) {
	account := newAccount("test")
	out := newPublisher()
	stop := PublishPlatformSessions(account, out.publish, nil)
	t.Cleanup(stop)
	select {
	case <-out.updated:
	case <-time.After(5 * time.Second):
		t.Fatal("the initial session was never published")
	}
	close(account.ended)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if session := out.last(); session == nil {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("published = %+v; want a cleared session after the stream ended", out.last())
}

func TestPublishPlatformSessionsSuppressesAReadDuringDisposal(t *testing.T) {
	account := newAccount("stale")
	// The read blocks until the test disposes the lifetime.
	readStarted := make(chan struct{})
	readRelease := make(chan struct{})
	account.mu.Lock()
	account.token = "test"
	account.mu.Unlock()
	blocking := &blockingAccount{account: account, started: readStarted, release: readRelease}
	out := newPublisher()
	stop := PublishPlatformSessions(blocking, out.publish, nil)

	select {
	case <-readStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("the credential read never started")
	}
	stopped := make(chan struct{})
	go func() {
		stop()
		close(stopped)
	}()
	// Wait for the disposal clear before releasing the read, so the read really
	// completes inside the disposed lifetime.
	deadline := time.Now().Add(5 * time.Second)
	for out.count() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if out.count() == 0 {
		t.Fatal("disposal never cleared the session")
	}
	close(readRelease)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("stop did not finish after the read was released")
	}
	if sessions := out.all(); len(sessions) != 1 || sessions[0] != nil {
		t.Fatalf("published = %+v; want the disposal clear only", sessions)
	}
}

// blockingAccount blocks the first credential read until released.
type blockingAccount struct {
	account *accountDouble
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

// GetPlatformSession implements PlatformAccount.
func (b *blockingAccount) GetPlatformSession() (*deepseekaccount.PlatformSession, error) {
	b.once.Do(func() { close(b.started) })
	<-b.release
	return b.account.GetPlatformSession()
}

// Watch implements PlatformAccount.
func (b *blockingAccount) Watch(ctx context.Context, includeIdentityChanges bool, yield func(deepseekaccount.AccountUpdate) error) error {
	return b.account.Watch(ctx, includeIdentityChanges, yield)
}

func TestPublishPlatformSessionsReportsSubscriptionFailures(t *testing.T) {
	account := &failingAccount{}
	out := newPublisher()
	var mu sync.Mutex
	var warnings []error
	stop := PublishPlatformSessions(account, out.publish, func(err error) {
		mu.Lock()
		warnings = append(warnings, err)
		mu.Unlock()
	})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		count := len(warnings)
		mu.Unlock()
		if count > 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	stop()
	mu.Lock()
	defer mu.Unlock()
	if len(warnings) != 1 || warnings[0].Error() != "subscription failed" {
		t.Fatalf("warnings = %v; want the subscription failure", warnings)
	}
}

// failingAccount fails its subscription immediately.
type failingAccount struct{}

// GetPlatformSession implements PlatformAccount.
func (failingAccount) GetPlatformSession() (*deepseekaccount.PlatformSession, error) {
	return nil, nil
}

// Watch implements PlatformAccount.
func (failingAccount) Watch(context.Context, bool, func(deepseekaccount.AccountUpdate) error) error {
	return errors.New("subscription failed")
}
