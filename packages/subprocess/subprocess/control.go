// Port of DSH packages/subprocess/subprocess/src/control.ts.
//
// Inherited byte-channel protocol shared by subprocess launchers and children.

package subprocess

import (
	"errors"
	"io"
	"net"
	"os"
)

// SubprocessControlFD is the child descriptor reserved for the optional
// subprocess control channel.
const SubprocessControlFD = 7

// SubprocessControlEnv is the private launch marker consumed before a child
// executes application code.
const SubprocessControlEnv = "DSH_SUBPROCESS_CONTROL"

// OpenInheritedControlChannel consumes the launch marker and opens the
// inherited control channel at fd 7. Call once before executing untrusted
// code; messages remain untrusted even though the endpoint was inherited.
func OpenInheritedControlChannel() (io.ReadWriteCloser, error) {
	marker := os.Getenv(SubprocessControlEnv)
	_ = os.Unsetenv(SubprocessControlEnv)
	if marker != "pipe" {
		return nil, errors.New("subprocess control channel was not inherited")
	}
	file := os.NewFile(uintptr(SubprocessControlFD), "subprocess-control")
	if file == nil {
		return nil, errors.New("subprocess control channel was not inherited")
	}
	// On POSIX the endpoint is a socket; prefer a net.Conn (half-close
	// capable) and fall back to the raw file (Windows pipe).
	if conn, err := net.FileConn(file); err == nil {
		_ = file.Close()
		return conn, nil
	}
	return file, nil
}
