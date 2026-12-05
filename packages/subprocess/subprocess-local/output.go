// Port of DSH packages/subprocess/subprocess-local/src/output.ts.
//
// Bounded output tails and private spill files shared by process providers.

package subprocesslocal

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// SpillFailureReporter receives one spill failure so the owner can log it.
// Called at most once per collector, after the spill has been discarded.
type SpillFailureReporter func(err error, label string)

// SpillOptions is the spill storage for one collected stream.
type SpillOptions struct {
	// MaxBytes is the whole-stream byte cap beyond which an incomplete spill is discarded.
	MaxBytes int64
	// Dir is the private directory receiving the spill file.
	Dir string
	// OnFailure is the owner-side report of a spill open or write failure.
	OnFailure SpillFailureReporter
}

var (
	spillCounter      atomic.Int64
	defaultSpillDir   string
	defaultSpillErr   error
	defaultSpillDirMu sync.Mutex
)

// privateSpillDir is the default spill location: a private (0700)
// per-process directory under the OS tmpdir, created lazily once.
//
// DEVIATION (PARITY.md): DSH removes the directory at a JavaScript-observable
// exit when it holds no completed spill file; Go has no exit hook, so
// RemoveEmptySpillDir is exported for the host's shutdown path.
func privateSpillDir() (string, error) {
	defaultSpillDirMu.Lock()
	defer defaultSpillDirMu.Unlock()
	if defaultSpillDir == "" && defaultSpillErr == nil {
		defaultSpillDir, defaultSpillErr = os.MkdirTemp("", "dsh-subprocess-")
	}
	return defaultSpillDir, defaultSpillErr
}

// RemoveEmptySpillDir removes the per-process spill directory when it holds
// no completed spill file (a non-empty directory is kept).
func RemoveEmptySpillDir() {
	defaultSpillDirMu.Lock()
	dir := defaultSpillDir
	defaultSpillDirMu.Unlock()
	if dir != "" {
		_ = os.Remove(dir)
	}
}

// reportSpillFailureToStderr is the reporter used when no owner supplies one.
func reportSpillFailureToStderr(err error, label string) {
	fmt.Fprintf(os.Stderr, "dsh-subprocess-local: %s spill failed; only the in-memory tail is retained: %v\n", label, err)
}

// SpillLogger is the logger surface LogSpillFailure writes to.
type SpillLogger interface {
	Error(message string, detail ...any)
}

// LogSpillFailure builds the reporter an owner passes as SpillOptions.OnFailure.
func LogSpillFailure(logger func(message string, err error), owner string) SpillFailureReporter {
	return func(err error, label string) {
		message := fmt.Sprintf("%s could not write the complete %s stream to its spill file; the result keeps only the in-memory tail and reports no full-output path.", owner, label)
		if errors.Is(err, fs.ErrNotExist) {
			message += " The spill directory no longer exists; a temporary-file cleaner removing it while empty is the usual cause."
		}
		logger(message, err)
	}
}

// ManagedProcessBinding holds the inputs a managed process needs before its
// output streams are bound.
type ManagedProcessBinding struct {
	SpillDir       string
	OnSpillFailure SpillFailureReporter
}

// PrepareManagedProcessBinding resolves spill inputs: the directory defaults
// to the private per-process directory, the reporter to a stderr line.
func PrepareManagedProcessBinding(spillDir string, onSpillFailure SpillFailureReporter) (ManagedProcessBinding, error) {
	if spillDir == "" {
		dir, err := privateSpillDir()
		if err != nil {
			return ManagedProcessBinding{}, err
		}
		spillDir = dir
	}
	if onSpillFailure == nil {
		onSpillFailure = reportSpillFailureToStderr
	}
	return ManagedProcessBinding{SpillDir: spillDir, OnSpillFailure: onSpillFailure}, nil
}

// spillStream is the open spill file's write/close surface (node:fs
// writeSync/closeSync).
type spillStream interface {
	Write(p []byte) (int, error)
	Close() error
}

// spillStore is the collector's private filesystem surface: the exclusive
// open and the withdraw unlink. DSH replaces node:fs per test with vi.spyOn;
// Go has no module-level mock layer, so the two calls arrive as a seam that
// defaults to the real filesystem (PARITY deviation 8).
type spillStore interface {
	OpenExclusive(path string) (spillStream, error)
	Remove(path string) error
}

// osSpillStore is the real filesystem.
type osSpillStore struct{}

func (osSpillStore) OpenExclusive(path string) (spillStream, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}

func (osSpillStore) Remove(path string) error { return os.Remove(path) }

// OutputCollector collects one stream with a bounded in-memory tail. With
// spill options, on first overflow a spill file is created and every chunk
// (including those already collected) is appended there while the full
// stream remains within the cap. Spilling is best-effort and never
// interrupts in-memory collection.
type OutputCollector struct {
	mu            sync.Mutex
	maxBytes      int64
	label         string
	spill         *SpillOptions
	store         spillStore
	chunks        [][]byte
	bytes         int64
	dropped       bool
	spillFile     spillStream
	spillPath     string
	spillDisabled bool
	total         int64
}

var _ subprocess.OutputReader = (*OutputCollector)(nil)

// NewOutputCollector builds a collector; a nil spill keeps the tail only.
func NewOutputCollector(maxBytes int64, label string, spill *SpillOptions) *OutputCollector {
	return newOutputCollectorWithStore(maxBytes, label, spill, osSpillStore{})
}

// newOutputCollectorWithStore builds a collector over an injected spill
// filesystem (the seam DSH reaches through vi.spyOn on node:fs).
func newOutputCollectorWithStore(maxBytes int64, label string, spill *SpillOptions, store spillStore) *OutputCollector {
	return &OutputCollector{maxBytes: maxBytes, label: label, spill: spill, store: store, spillDisabled: spill == nil}
}

// Push ingests one stream chunk (copied).
func (c *OutputCollector) Push(data []byte) {
	chunk := append([]byte(nil), data...)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.total += int64(len(chunk))
	overflows := c.bytes+int64(len(chunk)) > c.maxBytes
	if c.spill != nil && !c.spillDisabled && (overflows || c.spillFile != nil) {
		c.spillAll(chunk)
	}
	c.chunks = append(c.chunks, chunk)
	c.bytes += int64(len(chunk))
	for c.bytes > c.maxBytes {
		head := c.chunks[0]
		excess := c.bytes - c.maxBytes
		if int64(len(head)) <= excess {
			c.chunks = c.chunks[1:]
			c.bytes -= int64(len(head))
		} else {
			// Trim the head so the retained window is byte-exact at the cap.
			c.chunks[0] = head[excess:]
			c.bytes -= excess
		}
		c.dropped = true
	}
}

func (c *OutputCollector) spillAll(chunk []byte) {
	if c.total > c.spill.MaxBytes {
		c.discardSpill()
		return
	}
	err := func() error {
		if c.spillFile == nil {
			// Random suffix + O_EXCL + owner-only mode: defeats spill-path
			// prediction and symlink planting in shared tmp dirs. The path is
			// published only once the open succeeded, so a failed open
			// (EEXIST on a planted entry included) never lets discardSpill
			// unlink a path this process did not create.
			suffix := make([]byte, 6)
			_, _ = rand.Read(suffix)
			path := filepath.Join(c.spill.Dir, fmt.Sprintf("dsh-subprocess-%d-%d-%s-%s.log",
				os.Getpid(), spillCounter.Add(1), hex.EncodeToString(suffix), c.label))
			file, err := c.store.OpenExclusive(path)
			if err != nil {
				return err
			}
			c.spillFile, c.spillPath = file, path
			for _, prior := range c.chunks {
				if _, err := file.Write(prior); err != nil {
					return err
				}
			}
		}
		_, err := c.spillFile.Write(chunk)
		return err
	}()
	if err != nil {
		c.discardSpill()
		func() {
			defer func() {
				if failure := recover(); failure != nil {
					fmt.Fprintf(os.Stderr, "dsh-subprocess-local: spill failure reporter threw: %v\n", failure)
				}
			}()
			c.spill.OnFailure(err, c.label)
		}()
	}
}

func (c *OutputCollector) discardSpill() {
	file, path := c.spillFile, c.spillPath
	c.spillFile, c.spillPath = nil, ""
	c.spillDisabled = true
	if file != nil {
		if err := file.Close(); err != nil {
			// Retain the descriptor so seal() can retry the failed close
			// (DSH keeps spillFd for the same reason). The path is no longer
			// advertised, so a later close failure just drops it again.
			c.spillFile = file
		}
	}
	if path != "" {
		_ = c.store.Remove(path)
	}
}

func (c *OutputCollector) joined() []byte {
	out := make([]byte, 0, c.bytes)
	for _, chunk := range c.chunks {
		out = append(out, chunk...)
	}
	return out
}

// ReadFromByte reads everything pushed since fromByte (DSH `readFrom`).
func (c *OutputCollector) ReadFromByte(fromByte int64) subprocess.OutputRead {
	c.mu.Lock()
	defer c.mu.Unlock()
	windowStart := c.total - c.bytes
	buffer := c.joined()
	lossy := fromByte < windowStart
	slice := buffer
	if !lossy {
		offset := fromByte - windowStart
		if offset > int64(len(buffer)) {
			offset = int64(len(buffer))
		}
		slice = buffer[offset:]
	}
	return subprocess.OutputRead{Text: decodeUTF8(slice), NextOffset: c.total, Lossy: lossy, SpillPath: c.spillPath}
}

// Snapshot copies the retained raw tail with the total observed byte count.
func (c *OutputCollector) Snapshot() ([]byte, int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.joined(), c.total
}

// Seal closes the spill file once the stream has ended; a failed close stops
// advertising the spill path. Idempotent.
func (c *OutputCollector) Seal() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sealLocked()
}

func (c *OutputCollector) sealLocked() {
	if c.spillFile == nil {
		return
	}
	if err := c.spillFile.Close(); err != nil {
		c.spillPath = ""
	}
	c.spillFile = nil
}

// Finalize seals the spill file and returns the final output.
func (c *OutputCollector) Finalize() subprocess.CollectedOutput {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sealLocked()
	return subprocess.CollectedOutput{Text: decodeUTF8(c.joined()), Truncated: c.dropped, SpillPath: c.spillPath}
}
