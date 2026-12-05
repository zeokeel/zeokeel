// Ports DSH packages/ssh/ssh/tests/stream-timeout.spec.ts plus Go-only
// checks of the TLS-PSK profile: Go↔Go, wrong keys, and interoperability
// with Node's OpenSSL (the DSH runtime) when `node` is on PATH.

package ssh

import (
	"github.com/zeokeel/zeokeel/internal/testenv"

	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func randomKey(t *testing.T) ([]byte, string) {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	return key, hex.EncodeToString(key)
}

func TestTLSPSKRoundTripAndHalfClose(t *testing.T) {
	key, capability := randomKey(t)
	a, b := net.Pipe()
	type accepted struct {
		conn net.Conn
		err  error
	}
	server := make(chan accepted, 1)
	go func() { c, err := AcceptStream(b, key, 5*time.Second); server <- accepted{c, err} }()
	client, err := AuthenticateStream(context.Background(), a, capability, 5000)
	if err != nil {
		t.Fatal(err)
	}
	s := <-server
	if s.err != nil {
		t.Fatal(s.err)
	}
	payload := bytes.Repeat([]byte("dsh"), 20_000) // spans several records
	go func() {
		_, _ = client.Write(payload)
		_ = client.(interface{ CloseWrite() error }).CloseWrite()
	}()
	got, err := io.ReadAll(s.conn)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatal(len(got), err)
	}
	go func() { _, _ = s.conn.Write([]byte("reply")); _ = s.conn.Close() }()
	reply := make([]byte, 5)
	if _, err := io.ReadFull(client, reply); err != nil || string(reply) != "reply" {
		t.Fatal(string(reply), err)
	}
	_ = client.Close()
}

func TestTLSPSKRejectsAWrongKey(t *testing.T) {
	key, _ := randomKey(t)
	_, other := randomKey(t)
	a, b := net.Pipe()
	server := make(chan error, 1)
	go func() { _, err := AcceptStream(b, key, 5*time.Second); server <- err }()
	if _, err := AuthenticateStream(context.Background(), a, other, 5000); err == nil {
		t.Fatal("wrong key authenticated")
	}
	if err := <-server; err == nil {
		t.Fatal("server accepted a wrong key")
	}
}

func TestClosesATransportWhosePeerNeverCompletesAuthentication(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			_, _ = io.Copy(io.Discard, conn)
			conn.Close()
		}
	}()
	raw, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AuthenticateStream(context.Background(), raw, strings.Repeat("a", 64), 25); err == nil || err.Error() != "SSH stream authentication timed out" {
		t.Fatal(err)
	}
	if _, err := raw.Write([]byte("x")); err == nil {
		t.Fatal("transport not destroyed")
	}
}

func TestAuthenticationHonoursCancellation(t *testing.T) {
	a, _ := net.Pipe()
	ctx, cancel := context.WithCancelCause(context.Background())
	reason := context.Canceled
	go func() { time.Sleep(20 * time.Millisecond); cancel(reason) }()
	if _, err := AuthenticateStream(ctx, a, strings.Repeat("a", 64), 5000); err != reason {
		t.Fatal(err)
	}
}

// nodeScript writes a test-owned Node script (not a DSH script) that runs
// Node's TLS-PSK with DSH's exact options.
func nodeScript(t *testing.T, body string) string {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		testenv.SkipDependency(t, "node (Node TLS-PSK interoperability)", err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "psk.cjs")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const nodeOptions = `const options = { ciphers: 'PSK-AES256-GCM-SHA384', minVersion: 'TLSv1.2', maxVersion: 'TLSv1.2' };`

func TestTLSPSKInteroperatesWithANodeServer(t *testing.T) {
	script := nodeScript(t, `const tls = require('node:tls');
`+nodeOptions+`
const [socketPath, key] = process.argv.slice(2);
const server = tls.createServer({ ...options, allowHalfOpen: true,
  pskCallback: (_s, identity) => identity === 'dsh-stream' ? Buffer.from(key, 'hex') : null }, (socket) => {
  const chunks = [];
  socket.on('data', c => chunks.push(c));
  socket.on('end', () => { socket.end('echo:' + Buffer.concat(chunks).toString()); server.close(); });
});
server.listen(socketPath, () => console.log('ready'));
`)
	_, capability := randomKey(t)
	socketPath := filepath.Join(t.TempDir(), "s")
	cmd := exec.Command("node", script, socketPath, capability)
	stdout, _ := cmd.StdoutPipe()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	ready := make([]byte, 6)
	if _, err := io.ReadFull(stdout, ready); err != nil {
		t.Fatal(err, stderr.String())
	}
	raw, err := net.Dial("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := AuthenticateStream(context.Background(), raw, capability, 5000)
	if err != nil {
		t.Fatal(err, stderr.String())
	}
	if _, err := conn.Write([]byte("hello from go")); err != nil {
		t.Fatal(err)
	}
	_ = conn.(interface{ CloseWrite() error }).CloseWrite()
	got, err := io.ReadAll(conn)
	if err != nil || string(got) != "echo:hello from go" {
		t.Fatal(string(got), err, stderr.String())
	}
	_ = cmd.Wait()
}

func TestTLSPSKInteroperatesWithANodeClient(t *testing.T) {
	script := nodeScript(t, `const tls = require('node:tls');
const net = require('node:net');
`+nodeOptions+`
const [socketPath, key] = process.argv.slice(2);
const raw = net.createConnection({ path: socketPath, allowHalfOpen: true });
raw.on('connect', () => {
  const stream = tls.connect({ ...options, socket: raw, rejectUnauthorized: true,
    pskCallback: () => ({ psk: Buffer.from(key, 'hex'), identity: 'dsh-stream' }),
    checkServerIdentity: () => undefined });
  stream.on('secureConnect', () => { stream.disableRenegotiation(); stream.end('hello from node'); });
  const chunks = [];
  stream.on('data', c => chunks.push(c));
  stream.on('end', () => { process.stdout.write(Buffer.concat(chunks).toString()); });
  stream.on('error', e => { console.error(e); process.exit(1); });
});
`)
	key, capability := randomKey(t)
	socketPath := filepath.Join(t.TempDir(), "s")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan error, 1)
	go func() {
		raw, err := listener.Accept()
		if err != nil {
			done <- err
			return
		}
		conn, err := AcceptStream(raw, key, 5*time.Second)
		if err != nil {
			done <- err
			return
		}
		got, err := io.ReadAll(conn)
		if err == nil {
			_, err = conn.Write(append([]byte("echo:"), got...))
		}
		_ = conn.(interface{ CloseWrite() error }).CloseWrite()
		done <- err
	}()
	out, err := exec.Command("node", script, socketPath, capability).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if string(out) != "echo:hello from node" {
		t.Fatal(string(out))
	}
}
