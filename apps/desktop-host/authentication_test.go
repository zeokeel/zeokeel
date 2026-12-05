// Port of DSH apps/desktop-host/tests/authentication.spec.ts (channel half).
//
// The reference spec's last case drives a real Cordis tree, webserver, and
// WebSocket to prove the provider registers its own Peer and withdraws with its
// owner; that half belongs to packages/host/authentication-desktop, whose
// plugin_test.go covers it. The credential receipt state machine is tested
// here against a channel double, case for case.

package desktophost

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"sync"
	"testing"
)

// channelDouble is the private parent channel as a test observer: it records
// listener installs and lets the test emit messages and disconnects.
type channelDouble struct {
	mu           sync.Mutex
	connected    bool
	onMessage    func(Message)
	onDisconnect func()
}

// newChannel returns a connected channel double.
func newChannel() *channelDouble { return &channelDouble{connected: true} }

// Connected implements Channel.
func (c *channelDouble) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connected
}

// Subscribe implements Channel.
func (c *channelDouble) Subscribe(onMessage func(Message), onDisconnect func()) func() {
	c.mu.Lock()
	c.onMessage, c.onDisconnect = onMessage, onDisconnect
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		c.onMessage, c.onDisconnect = nil, nil
		c.mu.Unlock()
	}
}

// emit delivers one message to the installed listener.
func (c *channelDouble) emit(message Message) {
	c.mu.Lock()
	listener := c.onMessage
	c.mu.Unlock()
	if listener != nil {
		listener(message)
	}
}

// disconnect delivers the disconnect notification.
func (c *channelDouble) disconnect() {
	c.mu.Lock()
	c.connected = false
	listener := c.onDisconnect
	c.mu.Unlock()
	if listener != nil {
		listener()
	}
}

// listenerCount reports installed listeners over the two events.
func (c *channelDouble) listenerCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	count := 0
	if c.onMessage != nil {
		count++
	}
	if c.onDisconnect != nil {
		count++
	}
	return count
}

// secret renders 32 random bytes in unpadded base64url.
func secret(t *testing.T) string {
	t.Helper()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func TestReceiptListensBeforeDeliveryAndAcceptsOneCredential(t *testing.T) {
	channel := newChannel()
	received := ReceiveSecret(channel)
	t.Cleanup(received.Dispose)
	value := secret(t)
	channel.emit(Message{"type": "unrelated"})
	channel.emit(Message{"type": "desktop-auth", "secret": value})
	got, err := received.Wait(context.Background())
	if err != nil || got != value {
		t.Fatalf("Wait = %q, %v; want the delivered credential", got, err)
	}
	if received.Aborted() {
		t.Fatal("a delivered credential must not abort the lifetime")
	}
	if channel.listenerCount() != 2 {
		t.Fatalf("listeners still installed after delivery = %d; want 2", channel.listenerCount())
	}
	received.Dispose()
	if channel.listenerCount() != 0 {
		t.Fatalf("listeners after Dispose = %d; want 0", channel.listenerCount())
	}
}

func TestReceiptRejectsMalformedAuthenticationWithoutEchoingInput(t *testing.T) {
	cases := []struct {
		name    string
		message Message
	}{
		{"missing secret", Message{"type": "desktop-auth"}},
		{"malformed secret", Message{"type": "desktop-auth", "secret": "bad-secret"}},
		{"short secret", Message{"type": "desktop-auth", "secret": strings.Repeat("A", 42) + "B"}},
		{"extra field", Message{"type": "desktop-auth", "secret": strings.Repeat("A", 43), "extra": true}},
		{"non url alphabet", Message{"type": "desktop-auth", "secret": strings.Repeat("+", 43)}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			channel := newChannel()
			received := ReceiveSecret(channel)
			channel.emit(testCase.message)
			_, err := received.Wait(context.Background())
			if err == nil || err.Error() != "Desktop authentication message is invalid" {
				t.Fatalf("Wait error = %v; want the invalid-message failure", err)
			}
			var end *DesktopAuthenticationEnd
			if errors.As(err, &end) {
				t.Fatalf("malformed input must not be reported as %v", end)
			}
			if strings.Contains(err.Error(), "bad-secret") {
				t.Fatal("the failure echoed the received value")
			}
			if !received.Aborted() {
				t.Fatal("the lifetime must abort on invalid input")
			}
			if channel.listenerCount() != 0 {
				t.Fatalf("listeners after invalid input = %d; want 0", channel.listenerCount())
			}
		})
	}
}

func TestReceiptDistinguishesPendingTermination(t *testing.T) {
	for _, kind := range []EndKind{EndDisconnected, EndShutdown} {
		t.Run(string(kind), func(t *testing.T) {
			channel := newChannel()
			received := ReceiveSecret(channel)
			if kind == EndDisconnected {
				channel.disconnect()
			} else {
				channel.emit(Message{"type": "shutdown"})
			}
			_, err := received.Wait(context.Background())
			var end *DesktopAuthenticationEnd
			if !errors.As(err, &end) || end.Kind != kind {
				t.Fatalf("Wait error = %v; want DesktopAuthenticationEnd{%s}", err, kind)
			}
			if !received.Aborted() {
				t.Fatal("the lifetime must abort")
			}
			if channel.listenerCount() != 0 {
				t.Fatalf("listeners after termination = %d; want 0", channel.listenerCount())
			}
			// Later messages cannot revive an ended receipt.
			channel.emit(Message{"type": "desktop-auth", "secret": secret(t)})
			if _, again := received.Wait(context.Background()); !errors.As(again, &end) {
				t.Fatalf("second Wait = %v; want the same termination", again)
			}
		})
	}
}

func TestReceiptRetainsTerminationAfterCredentialsArrive(t *testing.T) {
	for _, kind := range []EndKind{EndDisconnected, EndShutdown} {
		t.Run(string(kind), func(t *testing.T) {
			channel := newChannel()
			received := ReceiveSecret(channel)
			value := secret(t)
			channel.emit(Message{"type": "desktop-auth", "secret": value})
			if kind == EndDisconnected {
				channel.disconnect()
			} else {
				channel.emit(Message{"type": "shutdown"})
			}
			got, err := received.Wait(context.Background())
			if err != nil || got != value {
				t.Fatalf("Wait = %q, %v; want the delivered credential retained", got, err)
			}
			var end *DesktopAuthenticationEnd
			if !errors.As(received.Err(), &end) || end.Kind != kind {
				t.Fatalf("Err = %v; want DesktopAuthenticationEnd{%s}", received.Err(), kind)
			}
			if channel.listenerCount() != 0 {
				t.Fatalf("listeners after termination = %d; want 0", channel.listenerCount())
			}
		})
	}
}

func TestReceiptDisposeWhileWaitingIsNotParentShutdown(t *testing.T) {
	channel := newChannel()
	received := ReceiveSecret(channel)
	received.Dispose()
	_, err := received.Wait(context.Background())
	if err == nil || err.Error() != "Desktop authentication receiver disposed" {
		t.Fatalf("Wait error = %v; want the dispose failure", err)
	}
	var end *DesktopAuthenticationEnd
	if errors.As(err, &end) {
		t.Fatal("dispose must not look like parent termination")
	}
	if channel.listenerCount() != 0 {
		t.Fatalf("listeners after Dispose = %d; want 0", channel.listenerCount())
	}
}

func TestReceiptRefusesAlreadyDisconnectedChannel(t *testing.T) {
	channel := newChannel()
	channel.connected = false
	received := ReceiveSecret(channel)
	_, err := received.Wait(context.Background())
	var end *DesktopAuthenticationEnd
	if !errors.As(err, &end) || end.Kind != EndDisconnected {
		t.Fatalf("Wait error = %v; want DesktopAuthenticationEnd{disconnected}", err)
	}
	if channel.listenerCount() != 0 {
		t.Fatalf("listeners = %d; want 0", channel.listenerCount())
	}
}

func TestReceiptRejectsDuplicateCredentials(t *testing.T) {
	for _, same := range []bool{true, false} {
		for _, awaited := range []bool{false, true} {
			name := "different"
			if same {
				name = "same"
			}
			if awaited {
				name += " after await"
			}
			t.Run(name, func(t *testing.T) {
				channel := newChannel()
				received := ReceiveSecret(channel)
				value := secret(t)
				channel.emit(Message{"type": "desktop-auth", "secret": value})
				if awaited {
					if _, err := received.Wait(context.Background()); err != nil {
						t.Fatal(err)
					}
				}
				second := value
				if !same {
					second = secret(t)
				}
				channel.emit(Message{"type": "desktop-auth", "secret": second})
				got, err := received.Wait(context.Background())
				if err != nil || got != value {
					t.Fatalf("Wait = %q, %v; want the first credential", got, err)
				}
				if !received.Aborted() {
					t.Fatal("a duplicate credential ends the lifetime")
				}
				if reason := received.Err(); reason == nil || !strings.Contains(reason.Error(), "already received") {
					t.Fatalf("Err = %v; want the duplicate failure", reason)
				}
				if strings.Contains(received.Err().Error(), value) {
					t.Fatal("the duplicate failure echoed the credential")
				}
				if channel.listenerCount() != 0 {
					t.Fatalf("listeners = %d; want 0", channel.listenerCount())
				}
			})
		}
	}
}
