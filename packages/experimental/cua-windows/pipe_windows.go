//go:build windows

package cuawindows

import (
	"context"
	"errors"
	"io"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// dialPipe opens the helper's local named pipe for overlapped I/O, so reads
// and writes proceed concurrently and Close cancels a pending read (Node's
// `net.Socket#connect(\\.\pipe\…)`). A busy pipe is retried until the signal
// ends, as libuv waits for a free instance.
func dialPipe(signal context.Context, endpoint string) (io.ReadWriteCloser, error) {
	name, err := windows.UTF16PtrFromString(endpoint)
	if err != nil {
		return nil, err
	}
	for {
		handle, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil,
			windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED, 0)
		if err == nil {
			return os.NewFile(uintptr(handle), endpoint), nil
		}
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) {
			return nil, &os.PathError{Op: "open", Path: endpoint, Err: err}
		}
		if signal.Err() != nil {
			return nil, context.Cause(signal)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
