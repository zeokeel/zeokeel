//go:build !windows

package cuawindows

import (
	"context"
	"io"
	"net"
)

// dialPipe connects to the helper endpoint. Off Windows, Node's
// `net.Socket#connect(path)` is a Unix-domain stream socket; the WSL host
// itself uses the stdio bridge, so this path serves local endpoints only.
func dialPipe(signal context.Context, endpoint string) (io.ReadWriteCloser, error) {
	var dialer net.Dialer
	return dialer.DialContext(signal, "unix", endpoint)
}
