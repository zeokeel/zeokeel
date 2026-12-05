// Port of DSH apps/desktop/src/parent-authentication.ts (the parent half of
// the Desktop login) over the private channel that
// apps/desktop-host/src/authentication.ts reads.
//
// In DSH the Electron main process generates the Desktop credential and sends
// it once over the owned Host's `child_process` IPC channel; the Host's receipt
// (authentication.go) validates it, the `host-authentication-desktop` verifier
// accepts it as `dsh-desktop-session`, and the shell forwards every application
// request with that Cookie. Go runs shell and Host in one process, so the same
// contract is an in-memory channel:
//
//	shell                  channel                       Host
//	NewDesktopCredential   buffered one-shot message     ReceiveSecret (receipt)
//	Deliver (once)     ──▶  {type:"desktop-auth",...} ──▶ secret
//	                       (dropped after delivery)
//
// The credential lives only in process memory: it is never serialized, never
// written to disk, never logged, and both halves clear their copy on exit.
package desktophost

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"sync"
)

// DesktopSessionCookie is the Cookie name the Desktop verifier accepts
// (`packages/host/authentication-desktop`), identical to DSH's.
const DesktopSessionCookie = "dsh-desktop-session"

// DesktopCredential is one Desktop login: the secret the shell generates and
// holds, the private channel the Host reads it from, and the Cookie header the
// shell presents on every forwarded request (DSH `DesktopParentAuthentication`).
type DesktopCredential struct {
	// channel is the parent side of the private channel; the Host subscribes
	// to it through Channel().
	channel *credentialChannel
	// secret is the raw 32-byte credential; Clear zeroes it.
	mu     sync.Mutex
	secret []byte
	// delivered records the single delivery the parent may perform.
	delivered bool
}

// NewDesktopCredential returns a fresh credential: 32 random bytes, delivered
// to the Host as unpadded base64url (43 characters), the only shape the
// verifier accepts.
func NewDesktopCredential() (*DesktopCredential, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		// The failure carries no credential material.
		return nil, errors.New("desktop credential: entropy source unavailable")
	}
	return &DesktopCredential{channel: newCredentialChannel(), secret: raw}, nil
}

// Channel is the Host-side view of the private channel. The Host installs its
// receipt on it before the parent delivers (DSH passes `process` here).
func (c *DesktopCredential) Channel() Channel { return c.channel }

// Deliver sends the credential to the Host exactly once, as DSH's
// `deliver(channel)` does after the Host announces startup.
//
// A message delivered before the Host subscribes is buffered and handed to the
// receipt on subscription; either order is valid. A second delivery is a
// failure, and so is delivering a cleared credential. No error carries the
// credential.
func (c *DesktopCredential) Deliver() error {
	if c == nil {
		return errors.New("desktop credential: missing credential")
	}
	c.mu.Lock()
	if c.delivered {
		c.mu.Unlock()
		return errors.New("desktop credential: already delivered")
	}
	if len(c.secret) == 0 {
		c.mu.Unlock()
		return errors.New("desktop credential: the credential was cleared")
	}
	c.delivered = true
	secret := base64.RawURLEncoding.EncodeToString(c.secret)
	channel := c.channel
	c.mu.Unlock()
	if channel == nil {
		return errors.New("desktop credential: no private channel")
	}
	// The message is the credential's only copy on the channel; the channel
	// drops it as soon as the receipt has consumed it.
	channel.deliver(Message{"type": MessageDesktopAuth, "secret": secret})
	return nil
}

// Secret is the credential text (`readSecret` for the Desktop verifier), or ""
// once cleared. It exists only for the Host's own verifier wiring: DSH passes
// the same value as `readSecret: () => secret`, and nothing else in the shell
// reads it.
func (c *DesktopCredential) Secret() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.secret) == 0 {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(c.secret)
}

// Cookie is the Cookie header value the shell presents on every request to the
// owned Host (`dsh-desktop-session=<secret>`), or "" before delivery.
func (c *DesktopCredential) Cookie() string {
	secret := c.Secret()
	if secret == "" {
		return ""
	}
	return DesktopSessionCookie + "=" + secret
}

// String redacts the credential so a diagnostic that formats the value by
// accident cannot print it.
func (c *DesktopCredential) String() string { return "desktop credential" }

// GoString keeps %#v from reaching the bytes.
func (c *DesktopCredential) GoString() string { return "desktop credential" }

// Clear zeroes the shell's copy of the credential and ends the channel; the
// shell calls it on shutdown.
func (c *DesktopCredential) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	for i := range c.secret {
		c.secret[i] = 0
	}
	channel := c.channel
	c.secret = nil
	c.mu.Unlock()
	if channel != nil {
		channel.Close()
	}
}

// credentialChannel is the private channel in memory: one buffered message, one
// listener pair, and a disconnect notice. It behaves like the owned IPC channel
// DSH reads from, minus Node's EventEmitter bookkeeping (Channel).
type credentialChannel struct {
	mu           sync.Mutex
	pending      []Message
	connected    bool
	onMessage    func(Message)
	onDisconnect func()
}

// newCredentialChannel returns a connected, empty channel.
func newCredentialChannel() *credentialChannel {
	return &credentialChannel{connected: true}
}

// Connected implements Channel.
func (ch *credentialChannel) Connected() bool {
	ch.mu.Lock()
	defer ch.mu.Unlock()
	return ch.connected
}

// Subscribe implements Channel: it installs the listeners and hands any
// message that arrived before subscription to the new listener in order. A
// message is consumed exactly once.
func (ch *credentialChannel) Subscribe(onMessage func(Message), onDisconnect func()) func() {
	ch.mu.Lock()
	ch.onMessage, ch.onDisconnect = onMessage, onDisconnect
	pending := ch.pending
	ch.pending = nil
	ch.mu.Unlock()
	for _, message := range pending {
		if onMessage != nil {
			onMessage(message)
		}
	}
	return func() {
		ch.mu.Lock()
		ch.onMessage, ch.onDisconnect = nil, nil
		ch.mu.Unlock()
	}
}

// deliver hands one message to the listener, buffering it when the Host has not
// subscribed yet.
func (ch *credentialChannel) deliver(message Message) {
	ch.mu.Lock()
	if !ch.connected {
		ch.mu.Unlock()
		return
	}
	listener := ch.onMessage
	if listener == nil {
		ch.pending = append(ch.pending, message)
		ch.mu.Unlock()
		return
	}
	ch.mu.Unlock()
	listener(message)
}

// Close models the parent going away: buffered messages are dropped, and an
// installed disconnect listener is notified (ReceiveSecret turns that into
// *DesktopAuthenticationEnd).
func (ch *credentialChannel) Close() {
	ch.mu.Lock()
	if !ch.connected {
		ch.mu.Unlock()
		return
	}
	ch.connected = false
	ch.pending = nil
	listener := ch.onDisconnect
	ch.mu.Unlock()
	if listener != nil {
		listener()
	}
}
