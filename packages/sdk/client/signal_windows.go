//go:build windows

package sdkclient

import "os"

// syscallSIGTERM is unused on Windows (every signal maps to TerminateProcess);
// it exists so the dispose ladder compiles on both hosts.
func syscallSIGTERM() os.Signal { return os.Kill }
