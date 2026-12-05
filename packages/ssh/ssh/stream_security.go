// Port of DSH packages/ssh/ssh/src/stream-security.ts.
//
// TLS-PSK authenticates forwarded streams even when a remote pathname is
// replaced. DSH uses Node's OpenSSL with `PSK-AES256-GCM-SHA384`, TLS 1.2
// only, identity `dsh-stream`, no certificate. Go's crypto/tls has no PSK
// cipher suites, so this file implements exactly that one TLS 1.2 profile
// (RFC 5246 + RFC 4279 plain PSK + RFC 5487 AES-256-GCM-SHA384) over
// stdlib primitives: full handshake with Finished verification, AEAD
// records, close_notify. No other suite, no renegotiation, no resumption,
// no extended master secret is negotiated. Interoperability with Node is
// covered by tls_psk_node_test.go when `node` is on PATH.

package ssh

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha512"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net"
	"sync"
	"time"
)

// SSH_STREAM_TLS_OPTIONS is DSH's certificate-free PSK authentication and
// AEAD records; no unauthenticated cipher fallback.
var SSH_STREAM_TLS_OPTIONS = struct {
	Ciphers    string
	MinVersion string
	MaxVersion string
}{Ciphers: "PSK-AES256-GCM-SHA384", MinVersion: "TLSv1.2", MaxVersion: "TLSv1.2"}

// StreamIdentity is the PSK identity both ends use.
const StreamIdentity = "dsh-stream"

const (
	recordChangeCipherSpec = 20
	recordAlert            = 21
	recordHandshake        = 22
	recordApplicationData  = 23

	hsClientHello       = 1
	hsServerHello       = 2
	hsServerKeyExchange = 12
	hsServerHelloDone   = 14
	hsClientKeyExchange = 16
	hsFinished          = 20

	suitePSKAES256GCMSHA384 = 0x00a9
	scsvRenegotiation       = 0x00ff
	extRenegotiationInfo    = 0xff01

	alertCloseNotify       = 0
	alertHandshakeFailure  = 40
	alertDecryptError      = 51
	alertUnknownPSKIdentiy = 115

	maxPlaintext = 1 << 14
	maxRecord    = maxPlaintext + 2048
)

// tlsAlertError is a received or emitted fatal alert.
type tlsAlertError struct {
	description byte
	received    bool
}

func (e *tlsAlertError) Error() string {
	if e.received {
		return fmt.Sprintf("SSH stream TLS alert received: %d", e.description)
	}
	return fmt.Sprintf("SSH stream TLS handshake failed: alert %d", e.description)
}

func prfSHA384(secret []byte, label string, seed []byte, length int) []byte {
	labelSeed := append([]byte(label), seed...)
	mac := func(data ...[]byte) []byte {
		h := hmac.New(sha512.New384, secret)
		for _, d := range data {
			h.Write(d)
		}
		return h.Sum(nil)
	}
	out := make([]byte, 0, length+48)
	a := mac(labelSeed)
	for len(out) < length {
		out = append(out, mac(a, labelSeed)...)
		a = mac(a)
	}
	return out[:length]
}

// pskPremaster is RFC 4279 §2: N zero octets then the PSK, each length-prefixed.
func pskPremaster(psk []byte) []byte {
	out := make([]byte, 0, 4+2*len(psk))
	out = binary.BigEndian.AppendUint16(out, uint16(len(psk)))
	out = append(out, make([]byte, len(psk))...)
	out = binary.BigEndian.AppendUint16(out, uint16(len(psk)))
	return append(out, psk...)
}

type halfConn struct {
	aead cipher.AEAD
	iv   []byte
	seq  uint64
}

func newHalfConn(key, iv []byte) (*halfConn, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &halfConn{aead: aead, iv: append([]byte{}, iv...)}, nil
}

func (h *halfConn) seal(typ byte, plaintext []byte) []byte {
	explicit := binary.BigEndian.AppendUint64(nil, h.seq)
	nonce := append(append([]byte{}, h.iv...), explicit...)
	aad := binary.BigEndian.AppendUint64(nil, h.seq)
	aad = append(aad, typ, 3, 3)
	aad = binary.BigEndian.AppendUint16(aad, uint16(len(plaintext)))
	h.seq++
	return h.aead.Seal(explicit, nonce, plaintext, aad)
}

func (h *halfConn) open(typ byte, payload []byte) ([]byte, error) {
	if len(payload) < 8+h.aead.Overhead() {
		return nil, &tlsAlertError{description: alertDecryptError}
	}
	nonce := append(append([]byte{}, h.iv...), payload[:8]...)
	aad := binary.BigEndian.AppendUint64(nil, h.seq)
	aad = append(aad, typ, 3, 3)
	aad = binary.BigEndian.AppendUint16(aad, uint16(len(payload)-8-h.aead.Overhead()))
	plaintext, err := h.aead.Open(nil, nonce, payload[8:], aad)
	if err != nil {
		return nil, &tlsAlertError{description: alertDecryptError}
	}
	h.seq++
	return plaintext, nil
}

// pskConn is one authenticated TLS-PSK stream.
type pskConn struct {
	raw    net.Conn
	reader *bufio.Reader

	readMu  sync.Mutex
	in      *halfConn
	pending []byte
	readErr error

	writeMu   sync.Mutex
	out       *halfConn
	writeShut bool

	// stopCancel detaches the caller's post-authentication cancellation, which
	// destroys this stream and its transport (DSH keeps its `abort` listener on
	// the TLSSocket until the socket closes). cancelMu guards it: a context that
	// is cancelled while the handshake returns runs the callback concurrently.
	closeOnce  sync.Once
	cancelMu   sync.Mutex
	stopCancel func() bool

	// handshake state
	transcript hash.Hash
	hsBuffer   []byte
}

var _ net.Conn = (*pskConn)(nil)

func (c *pskConn) writeRecord(typ byte, payload []byte) error {
	if c.out != nil {
		payload = c.out.seal(typ, payload)
	}
	record := []byte{typ, 3, 3, 0, 0}
	binary.BigEndian.PutUint16(record[3:], uint16(len(payload)))
	_, err := c.raw.Write(append(record, payload...))
	return err
}

func (c *pskConn) readRecord() (byte, []byte, error) {
	header := make([]byte, 5)
	if _, err := io.ReadFull(c.reader, header); err != nil {
		return 0, nil, err
	}
	if header[1] != 3 {
		return 0, nil, errors.New("SSH stream TLS record has an unsupported version")
	}
	length := int(binary.BigEndian.Uint16(header[3:]))
	if length > maxRecord {
		return 0, nil, errors.New("SSH stream TLS record overflow")
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(c.reader, payload); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return 0, nil, err
	}
	typ := header[0]
	if c.in != nil {
		plaintext, err := c.in.open(typ, payload)
		if err != nil {
			return 0, nil, err
		}
		payload = plaintext
	}
	if typ == recordAlert {
		if len(payload) != 2 {
			return 0, nil, errors.New("SSH stream TLS alert is malformed")
		}
		if payload[1] == alertCloseNotify {
			return 0, nil, io.EOF
		}
		return 0, nil, &tlsAlertError{description: payload[1], received: true}
	}
	return typ, payload, nil
}

func (c *pskConn) sendAlert(description byte) {
	_ = c.writeRecord(recordAlert, []byte{2, description})
}

func handshakeMessage(typ byte, body []byte) []byte {
	out := []byte{typ, byte(len(body) >> 16), byte(len(body) >> 8), byte(len(body))}
	return append(out, body...)
}

func (c *pskConn) writeHandshake(messages ...[]byte) error {
	var payload []byte
	for _, message := range messages {
		c.transcript.Write(message)
		payload = append(payload, message...)
	}
	return c.writeRecord(recordHandshake, payload)
}

// readHandshake returns the next handshake message (header included).
func (c *pskConn) readHandshake() ([]byte, error) {
	for {
		if len(c.hsBuffer) >= 4 {
			length := int(c.hsBuffer[1])<<16 | int(c.hsBuffer[2])<<8 | int(c.hsBuffer[3])
			if length > maxRecord {
				return nil, errors.New("SSH stream TLS handshake message overflow")
			}
			if len(c.hsBuffer) >= 4+length {
				message := append([]byte{}, c.hsBuffer[:4+length]...)
				c.hsBuffer = c.hsBuffer[4+length:]
				return message, nil
			}
		}
		typ, payload, err := c.readRecord()
		if err != nil {
			return nil, err
		}
		if typ != recordHandshake {
			return nil, errors.New("SSH stream TLS unexpected record during handshake")
		}
		c.hsBuffer = append(c.hsBuffer, payload...)
	}
}

func (c *pskConn) readChangeCipherSpec() error {
	if len(c.hsBuffer) > 0 {
		return errors.New("SSH stream TLS handshake data before ChangeCipherSpec")
	}
	typ, payload, err := c.readRecord()
	if err != nil {
		return err
	}
	if typ != recordChangeCipherSpec || !bytes.Equal(payload, []byte{1}) {
		return errors.New("SSH stream TLS expected ChangeCipherSpec")
	}
	return nil
}

type keys struct {
	master               []byte
	clientKey, serverKey []byte
	clientIV, serverIV   []byte
}

func deriveKeys(psk, clientRandom, serverRandom []byte) keys {
	master := prfSHA384(pskPremaster(psk), "master secret", append(append([]byte{}, clientRandom...), serverRandom...), 48)
	block := prfSHA384(master, "key expansion", append(append([]byte{}, serverRandom...), clientRandom...), 72)
	return keys{master: master, clientKey: block[0:32], serverKey: block[32:64], clientIV: block[64:68], serverIV: block[68:72]}
}

func (c *pskConn) finished(master []byte, label string) []byte {
	return prfSHA384(master, label, c.transcript.Sum(nil), 12)
}

// clientHandshake runs the client side of the PSK profile.
func (c *pskConn) clientHandshake(psk []byte) error {
	clientRandom := make([]byte, 32)
	if _, err := rand.Read(clientRandom); err != nil {
		return err
	}
	hello := []byte{3, 3}
	hello = append(hello, clientRandom...)
	hello = append(hello, 0)                                                      // session id
	hello = append(hello, 0, 4, 0, suitePSKAES256GCMSHA384, 0, scsvRenegotiation) // suites
	hello = append(hello, 1, 0)                                                   // null compression
	if err := c.writeHandshake(handshakeMessage(hsClientHello, hello)); err != nil {
		return err
	}
	serverHello, err := c.readHandshake()
	if err != nil {
		return err
	}
	if serverHello[0] != hsServerHello {
		return errors.New("SSH stream TLS expected ServerHello")
	}
	c.transcript.Write(serverHello)
	body := serverHello[4:]
	if len(body) < 2+32+1 || body[0] != 3 || body[1] != 3 {
		c.sendAlert(alertHandshakeFailure)
		return errors.New("SSH stream TLS server did not negotiate TLS 1.2")
	}
	serverRandom := body[2:34]
	sessionLen := int(body[34])
	rest := body[35:]
	if sessionLen > 32 || len(rest) < sessionLen+3 {
		return errors.New("SSH stream TLS ServerHello is malformed")
	}
	rest = rest[sessionLen:]
	if binary.BigEndian.Uint16(rest) != suitePSKAES256GCMSHA384 || rest[2] != 0 {
		c.sendAlert(alertHandshakeFailure)
		return errors.New("SSH stream TLS server selected an unsupported cipher")
	}
	for {
		message, err := c.readHandshake()
		if err != nil {
			return err
		}
		c.transcript.Write(message)
		if message[0] == hsServerHelloDone {
			break
		}
		if message[0] != hsServerKeyExchange {
			return errors.New("SSH stream TLS unexpected server handshake message")
		}
	}
	identity := binary.BigEndian.AppendUint16(nil, uint16(len(StreamIdentity)))
	identity = append(identity, StreamIdentity...)
	if err := c.writeHandshake(handshakeMessage(hsClientKeyExchange, identity)); err != nil {
		return err
	}
	k := deriveKeys(psk, clientRandom, serverRandom)
	if err := c.writeRecord(recordChangeCipherSpec, []byte{1}); err != nil {
		return err
	}
	if c.out, err = newHalfConn(k.clientKey, k.clientIV); err != nil {
		return err
	}
	if err := c.writeHandshake(handshakeMessage(hsFinished, c.finished(k.master, "client finished"))); err != nil {
		return err
	}
	expected := c.finished(k.master, "server finished")
	if err := c.readChangeCipherSpec(); err != nil {
		return err
	}
	if c.in, err = newHalfConn(k.serverKey, k.serverIV); err != nil {
		return err
	}
	finished, err := c.readHandshake()
	if err != nil {
		return err
	}
	if finished[0] != hsFinished || !hmac.Equal(finished[4:], expected) {
		c.sendAlert(alertDecryptError)
		return errors.New("SSH stream TLS server Finished verification failed")
	}
	return nil
}

// serverHandshake runs the server side of the PSK profile.
func (c *pskConn) serverHandshake(psk []byte) error {
	clientHello, err := c.readHandshake()
	if err != nil {
		return err
	}
	if clientHello[0] != hsClientHello {
		return errors.New("SSH stream TLS expected ClientHello")
	}
	c.transcript.Write(clientHello)
	body := clientHello[4:]
	if len(body) < 2+32+1 || body[0] != 3 || body[1] < 3 {
		c.sendAlert(alertHandshakeFailure)
		return errors.New("SSH stream TLS client does not offer TLS 1.2")
	}
	clientRandom := body[2:34]
	rest := body[34:]
	sessionLen := int(rest[0])
	if len(rest) < 1+sessionLen+2 {
		return errors.New("SSH stream TLS ClientHello is malformed")
	}
	rest = rest[1+sessionLen:]
	suitesLen := int(binary.BigEndian.Uint16(rest))
	if len(rest) < 2+suitesLen+1 || suitesLen%2 != 0 {
		return errors.New("SSH stream TLS ClientHello is malformed")
	}
	offered, renegotiation := false, false
	for i := 0; i < suitesLen; i += 2 {
		switch binary.BigEndian.Uint16(rest[2+i:]) {
		case suitePSKAES256GCMSHA384:
			offered = true
		case scsvRenegotiation:
			renegotiation = true
		}
	}
	rest = rest[2+suitesLen:]
	compressionLen := int(rest[0])
	if len(rest) < 1+compressionLen || !bytes.Contains(rest[1:1+compressionLen], []byte{0}) {
		return errors.New("SSH stream TLS ClientHello is malformed")
	}
	rest = rest[1+compressionLen:]
	if len(rest) >= 2 {
		extensions := rest[2:]
		for len(extensions) >= 4 {
			typ := binary.BigEndian.Uint16(extensions)
			length := int(binary.BigEndian.Uint16(extensions[2:]))
			if len(extensions) < 4+length {
				return errors.New("SSH stream TLS ClientHello is malformed")
			}
			if typ == extRenegotiationInfo {
				renegotiation = true
			}
			extensions = extensions[4+length:]
		}
	}
	if !offered {
		c.sendAlert(alertHandshakeFailure)
		return errors.New("SSH stream TLS client does not offer PSK-AES256-GCM-SHA384")
	}
	serverRandom := make([]byte, 32)
	if _, err := rand.Read(serverRandom); err != nil {
		return err
	}
	hello := []byte{3, 3}
	hello = append(hello, serverRandom...)
	hello = append(hello, 0, 0, suitePSKAES256GCMSHA384, 0)
	if renegotiation {
		hello = append(hello, 0, 5, 0xff, 0x01, 0, 1, 0)
	}
	if err := c.writeHandshake(handshakeMessage(hsServerHello, hello), handshakeMessage(hsServerHelloDone, nil)); err != nil {
		return err
	}
	keyExchange, err := c.readHandshake()
	if err != nil {
		return err
	}
	if keyExchange[0] != hsClientKeyExchange {
		return errors.New("SSH stream TLS expected ClientKeyExchange")
	}
	c.transcript.Write(keyExchange)
	identity := keyExchange[4:]
	if len(identity) < 2 || int(binary.BigEndian.Uint16(identity)) != len(identity)-2 || string(identity[2:]) != StreamIdentity {
		c.sendAlert(alertUnknownPSKIdentiy)
		return errors.New("SSH stream TLS unknown PSK identity")
	}
	k := deriveKeys(psk, clientRandom, serverRandom)
	expected := c.finished(k.master, "client finished")
	if err := c.readChangeCipherSpec(); err != nil {
		return err
	}
	if c.in, err = newHalfConn(k.clientKey, k.clientIV); err != nil {
		return err
	}
	finished, err := c.readHandshake()
	if err != nil {
		return err
	}
	if finished[0] != hsFinished || !hmac.Equal(finished[4:], expected) {
		c.sendAlert(alertDecryptError)
		return errors.New("SSH stream TLS client Finished verification failed")
	}
	c.transcript.Write(finished)
	if err := c.writeRecord(recordChangeCipherSpec, []byte{1}); err != nil {
		return err
	}
	if c.out, err = newHalfConn(k.serverKey, k.serverIV); err != nil {
		return err
	}
	return c.writeHandshake(handshakeMessage(hsFinished, c.finished(k.master, "server finished")))
}

// Read implements net.Conn; a peer close_notify is io.EOF.
func (c *pskConn) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	for len(c.pending) == 0 {
		if c.readErr != nil {
			return 0, c.readErr
		}
		typ, payload, err := c.readRecord()
		if err != nil {
			c.readErr = err
			continue
		}
		switch typ {
		case recordApplicationData:
			c.pending = payload
		case recordHandshake:
			// Renegotiation is disabled (DSH disableRenegotiation): refuse.
			c.readErr = errors.New("SSH stream TLS renegotiation is disabled")
		default:
			c.readErr = errors.New("SSH stream TLS unexpected record")
		}
	}
	n := copy(p, c.pending)
	c.pending = c.pending[n:]
	return n, nil
}

// Write implements net.Conn.
func (c *pskConn) Write(p []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.writeShut {
		return 0, net.ErrClosed
	}
	written := 0
	for written < len(p) {
		chunk := p[written:min(len(p), written+maxPlaintext)]
		if err := c.writeRecord(recordApplicationData, chunk); err != nil {
			return written, err
		}
		written += len(chunk)
	}
	return written, nil
}

// CloseWrite sends close_notify and half-closes the transport (Node
// `socket.end()` under allowHalfOpen).
func (c *pskConn) CloseWrite() error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.writeShut {
		return nil
	}
	c.writeShut = true
	err := c.writeRecord(recordAlert, []byte{1, alertCloseNotify})
	if half, ok := c.raw.(interface{ CloseWrite() error }); ok {
		if closeErr := half.CloseWrite(); err == nil {
			err = closeErr
		}
	}
	return err
}

// Close implements net.Conn (destroy). It also releases cancellation of the
// stream, exactly when DSH's socket `close` removes its abort listener.
func (c *pskConn) Close() error {
	c.closeOnce.Do(func() {
		c.cancelMu.Lock()
		stop := c.stopCancel
		c.stopCancel = nil
		c.cancelMu.Unlock()
		if stop != nil {
			stop()
		}
	})
	return c.raw.Close()
}
func (c *pskConn) LocalAddr() net.Addr                { return c.raw.LocalAddr() }
func (c *pskConn) RemoteAddr() net.Addr               { return c.raw.RemoteAddr() }
func (c *pskConn) SetDeadline(t time.Time) error      { return c.raw.SetDeadline(t) }
func (c *pskConn) SetReadDeadline(t time.Time) error  { return c.raw.SetReadDeadline(t) }
func (c *pskConn) SetWriteDeadline(t time.Time) error { return c.raw.SetWriteDeadline(t) }

func newPskConn(raw net.Conn) *pskConn {
	return &pskConn{raw: raw, reader: bufio.NewReader(raw), transcript: sha512.New384()}
}

// handshake runs one side under a deadline and cancellation; the transport
// is destroyed on failure.
func handshake(ctx context.Context, raw net.Conn, timeout time.Duration, run func(*pskConn) error) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		_ = raw.Close()
		return nil, context.Cause(ctx)
	}
	conn := newPskConn(raw)
	timer := time.AfterFunc(timeout, func() { _ = raw.SetDeadline(time.Unix(1, 0)) })
	done := make(chan struct{})
	var aborted error
	var abortMu sync.Mutex
	go func() {
		select {
		case <-ctx.Done():
			abortMu.Lock()
			aborted = context.Cause(ctx)
			abortMu.Unlock()
			_ = raw.Close()
		case <-done:
		}
	}()
	err := run(conn)
	close(done)
	timedOut := !timer.Stop()
	abortMu.Lock()
	abortErr := aborted
	abortMu.Unlock()
	if err == nil && abortErr == nil && !timedOut {
		_ = raw.SetDeadline(time.Time{})
		// The caller's signal keeps ownership after authentication: aborting it
		// destroys the authenticated stream and, through it, the transport.
		if ctx.Done() != nil {
			stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
			conn.cancelMu.Lock()
			conn.stopCancel = stop
			conn.cancelMu.Unlock()
		}
		return conn, nil
	}
	_ = raw.Close()
	switch {
	case abortErr != nil:
		return nil, abortErr
	case timedOut:
		return nil, errors.New("SSH stream authentication timed out")
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, net.ErrClosed):
		return nil, errors.New("SSH stream closed during authentication")
	}
	return nil, err
}

// AuthenticateStream authenticates a forwarded socket with its private
// administrative-channel key (hexadecimal 256-bit capability); the key is
// never transmitted as data. The returned stream is authenticated; on
// failure the transport is destroyed.
func AuthenticateStream(ctx context.Context, raw net.Conn, capability string, timeoutMs int) (net.Conn, error) {
	psk, err := hex.DecodeString(capability)
	if err != nil {
		_ = raw.Close()
		return nil, err
	}
	return handshake(ctx, raw, time.Duration(timeoutMs)*time.Millisecond, func(c *pskConn) error { return c.clientHandshake(psk) })
}

// AcceptStream is the helper (server) side: it authenticates an accepted
// connection with the endpoint's key (DSH `tls.createServer` with
// pskCallback for identity `dsh-stream`).
func AcceptStream(raw net.Conn, psk []byte, timeout time.Duration) (net.Conn, error) {
	return handshake(context.Background(), raw, timeout, func(c *pskConn) error { return c.serverHandshake(psk) })
}
