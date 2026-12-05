// Port of DSH packages/deliverables/workspace-changes/src/capture.ts:
// whole-file captures around file-tool edits — the content of a path before
// the turn's first mutation of it and at turn end, stored content-addressed
// under the Session's temporary directory so both sides of a comparison
// survive later edits without depending on git.

package workspacechanges

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// binaryProbeBytes is the bytes git inspects for a NUL byte before treating
// content as binary.
const binaryProbeBytes = 8000

// Capture kinds.
const (
	// CaptureKindAbsent is no file at the path.
	CaptureKindAbsent = "absent"
	// CaptureKindOversized is a regular file larger than the configured cap; its
	// content is not stored.
	CaptureKindOversized = "oversized"
	// CaptureKindFile is a stored copy, named by the SHA-1 of its bytes.
	CaptureKindFile = "file"
)

// Capture is one captured side of a path.
type Capture struct {
	Kind string
	// File is the stored copy (CaptureKindFile only).
	File string
	// Binary reports a NUL byte in the copy's first 8000 bytes (CaptureKindFile only).
	Binary bool
}

// captureFileFunc is the CaptureFile seam (DSH tests spy on the module export).
var captureFileFunc = CaptureFile

// CaptureFile stores the current content of one path. At most maxBytes+1
// bytes are read, so a file that grows past the cap while it is read costs
// no more memory than the cap. It returns nil for a path that is neither
// absent nor a regular file, and fails when the path cannot be opened or
// read for a reason other than absence, or the copy cannot be written.
func CaptureFile(absolute, directory string, maxBytes int64) (*Capture, error) {
	handle, err := os.Open(absolute)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return &Capture{Kind: CaptureKindAbsent}, nil
		}
		return nil, err
	}
	content, err := func() ([]byte, error) {
		defer handle.Close()
		info, err := handle.Stat()
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, nil
		}
		probe := make([]byte, maxBytes+1)
		length, err := io.ReadFull(handle, probe)
		if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
			return nil, err
		}
		return probe[:length], nil
	}()
	if err != nil {
		return nil, err
	}
	if content == nil {
		return nil, nil
	}
	if int64(len(content)) > maxBytes {
		return &Capture{Kind: CaptureKindOversized}, nil
	}
	sum := sha1.Sum(content)
	file := filepath.Join(directory, hex.EncodeToString(sum[:]))
	if err := os.MkdirAll(directory, 0o777); err != nil {
		return nil, err
	}
	// Identical content across paths and turns shares one copy; O_EXCL keeps an existing copy as is.
	out, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err == nil {
		_, err = out.Write(content)
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return nil, err
		}
	} else if !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	probe := content
	if len(probe) > binaryProbeBytes {
		probe = probe[:binaryProbeBytes]
	}
	return &Capture{Kind: CaptureKindFile, File: file, Binary: bytes.IndexByte(probe, 0) >= 0}, nil
}

// SameCapture reports whether two captures are known to hold the same
// content. Two absent sides are the same; two stored copies are the same when
// their bytes hash alike; an oversized side is never known to match
// anything, since its content was not read.
func SameCapture(a, b Capture) bool {
	if a.Kind == CaptureKindAbsent || b.Kind == CaptureKindAbsent {
		return a.Kind == b.Kind
	}
	return a.Kind == CaptureKindFile && b.Kind == CaptureKindFile && a.File == b.File
}
