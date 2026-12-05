// DSH packages/credentials/credentials-local imports @deepseek-ai/dsh-atomic-write;
// these unexported wrappers keep the call sites unchanged while delegating to
// the shared port in packages/util/atomic-write (same temp naming, same
// `<file>.lock` protocol, so ZeoKeel and DSH serialize on the same lock).

package credentialslocal

import (
	"context"
	"io/fs"
	"time"

	atomicwrite "github.com/zeokeel/zeokeel/packages/util/atomic-write"
)

// writeFileAtomic is atomicwrite.WriteFileAtomic with positional modes.
func writeFileAtomic(filename string, content []byte, mode, dirMode fs.FileMode) error {
	return atomicwrite.WriteFileAtomic(filename, content, atomicwrite.WriteFileAtomicOptions{Mode: mode, DirMode: dirMode})
}

// withFileLock is atomicwrite.WithFileLock with an explicit wait.
func withFileLock[T any](filename string, wait time.Duration, op func() (T, error)) (T, error) {
	return atomicwrite.WithFileLock(context.Background(), filename, op, atomicwrite.WaitFor(wait))
}
