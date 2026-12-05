// Port of DSH packages/attachment/attachment-local/src/store.ts.
//
// Content-addressed, owner-private local attachment storage: the immutable
// publication protocol (staged write under `tmp/`, fsync, hard-link into
// place, digest-verified EEXIST deduplication, mode 0400, durable directory
// entries) and the normalized image objects `objects/<aa>/<sha256>`.

package attachmentlocal

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/util/fsmode"
)

var idPattern = regexp.MustCompile(`^sha256:([a-f0-9]{64})$`)

var (
	durableHomesMu sync.Mutex
	durableHomes   = map[string]bool{}
)

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func randomUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// isJSWhitespace is the set String.prototype.trim removes.
func isJSWhitespace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return r >= 0x2000 && r <= 0x200A
}

func jsTrim(value string) string { return strings.TrimFunc(value, isJSWhitespace) }

// lastSeparatorLeaf strips both separator styles by hand.
func lastSeparatorLeaf(value string) string {
	return value[max(strings.LastIndexByte(value, '/'), strings.LastIndexByte(value, '\\'))+1:]
}

var controlChars = regexp.MustCompile("[\x00-\x1f\x7f]")

// displayName strips path information and control characters and keeps at
// most 255 UTF-16 code units (a split surrogate pair is dropped whole).
func displayName(value *string) *string {
	if value == nil {
		return nil
	}
	clean := jsTrim(controlChars.ReplaceAllString(lastSeparatorLeaf(*value), ""))
	units := 0
	for i, r := range clean {
		n := utf16.RuneLen(r)
		if n < 0 {
			n = 1
		}
		if units+n > 255 {
			clean = clean[:i]
			break
		}
		units += n
	}
	if clean == "" {
		return nil
	}
	return &clean
}

func ensureReference(ref attachment.ImageAttachmentRef) (string, error) {
	match := idPattern.FindStringSubmatch(string(ref.AttachmentID))
	if match == nil {
		return "", attachment.NewAttachmentError("Attachment reference is invalid.", "INVALID_ATTACHMENT_REF", nil)
	}
	return match[1], nil
}

// NormalizedImagePath derives the absolute immutable-object path for one
// normalized attachment below root (`<home>/attachments/v1`).
func NormalizedImagePath(root string, ref attachment.ImageAttachmentRef) (string, error) {
	sum, err := ensureReference(ref)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "objects", sum[:2], sum), nil
}

func inspectMetadata(data []byte, declared attachment.ImageMediaType, limits attachment.ImageAttachmentLimits) (DetectedImage, error) {
	if len(data) == 0 {
		return DetectedImage{}, attachment.NewAttachmentError("Image is empty.", "INVALID_IMAGE", nil)
	}
	detected, err := DetectImage(data, DecodedImageLimits{MaxPixels: limits.MaxImagePixels, MaxDimension: limits.MaxImageDimension})
	if err != nil {
		return detected, err
	}
	if detected.MediaType != declared {
		return detected, attachment.NewAttachmentError("Declared image type does not match its bytes.", "IMAGE_TYPE_MISMATCH", nil)
	}
	return detected, nil
}

// ValidateImageFile runs the full admission policy, including normalization,
// without touching storage.
func ValidateImageFile(input attachment.SaveImageAttachment, limits attachment.ImageAttachmentLimits, policy NormalizationPolicy) error {
	_, err := PrepareImageFile(input, limits, policy)
	return err
}

// PreparedImageFile is a fully prepared normalized object.
type PreparedImageFile struct {
	Data []byte
	Ref  attachment.ImageAttachmentRef
}

// PrepareImageFile decodes, normalizes and verifies one submitted image.
func PrepareImageFile(input attachment.SaveImageAttachment, limits attachment.ImageAttachmentLimits, policy NormalizationPolicy) (PreparedImageFile, error) {
	if len(input.Data) > limits.MaxImageBytes {
		return PreparedImageFile{}, attachment.NewAttachmentError("Image exceeds the configured byte limit.", "IMAGE_TOO_LARGE", nil)
	}
	detected, err := inspectMetadata(input.Data, input.MediaType, limits)
	if err != nil {
		return PreparedImageFile{}, err
	}
	normalized, err := NormalizeImage(input.Data, detected, policy)
	if err != nil {
		return PreparedImageFile{}, err
	}
	ref := attachment.ImageAttachmentRef{
		AttachmentID: attachment.AttachmentID("sha256:" + digest(normalized.Data)),
		MediaType:    normalized.MediaType,
		Width:        normalized.Width,
		Height:       normalized.Height,
		Bytes:        len(normalized.Data),
		Name:         displayName(input.Name),
	}
	if detected.Width != normalized.Width || detected.Height != normalized.Height {
		ref.OriginalDimensions = &attachment.Dimensions{Width: detected.Width, Height: detected.Height}
	}
	return PreparedImageFile{Data: normalized.Data, Ref: ref}, nil
}

// syncDirectory makes a directory's entries durable. It is a variable so the
// durability test can record the fsync order, which DSH observes by mocking
// node:fs `open`.
var syncDirectory = func(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	handle, err := os.Open(path)
	if err != nil {
		return err
	}
	defer handle.Close()
	return handle.Sync()
}

// ensureDurableDirectory creates one private directory tree and syncs every
// ancestor entry up to the durable boundary.
func ensureDurableDirectory(path, boundary string) error {
	target, _ := filepath.Abs(path)
	stop, _ := filepath.Abs(boundary)
	if err := os.MkdirAll(target, 0o700); err != nil {
		return err
	}
	// POSIX-mode call: on Windows the platform has no equivalent, and failing
	// here would take the whole attachment store down (see packages/util/fsmode).
	if err := fsmode.Restrict(target, 0o700); err != nil {
		return err
	}
	for level := target; level != stop; {
		parent := filepath.Dir(level)
		if err := syncDirectory(parent); err != nil {
			return err
		}
		if parent == level {
			return nil
		}
		level = parent
	}
	return nil
}

func ensureDurableHome(path string) (string, error) {
	home, _ := filepath.Abs(path)
	durableHomesMu.Lock()
	defer durableHomesMu.Unlock()
	if !durableHomes[home] {
		if err := ensureDurableDirectory(home, filepath.VolumeName(home)+string(filepath.Separator)); err != nil {
			return "", err
		}
		durableHomes[home] = true
	}
	return home, nil
}

func writeFailed(err error) error {
	var attachmentErr *attachment.AttachmentError
	if errors.As(err, &attachmentErr) {
		return err
	}
	return attachment.NewAttachmentError("Unable to persist attachment.", "ATTACHMENT_WRITE_FAILED", err)
}

// CommitPreparedImageFile publishes one verified normalized image.
func CommitPreparedImageFile(root string, prepared PreparedImageFile) (attachment.ImageAttachmentRef, error) {
	sum, err := ensureReference(prepared.Ref)
	if err != nil {
		return attachment.ImageAttachmentRef{}, err
	}
	if digest(prepared.Data) != sum || len(prepared.Data) != prepared.Ref.Bytes {
		return attachment.ImageAttachmentRef{}, attachment.NewAttachmentError("Prepared attachment bytes do not match their reference.", "ATTACHMENT_CORRUPT", nil)
	}
	target, _ := NormalizedImagePath(root, prepared.Ref)
	if err := PublishImmutableObject(root, target, prepared.Data, sum); err != nil {
		return attachment.ImageAttachmentRef{}, err
	}
	return prepared.Ref, nil
}

// PublishImmutableObject publishes one immutable content-addressed object.
func PublishImmutableObject(root, target string, data []byte, sum string) error {
	staged, err := stageImmutableObject(nil, root, bytesReader(data))
	if err != nil {
		return err
	}
	if staged.sha256 != sum {
		_ = removeTemporary(staged.path)
		return attachment.NewAttachmentError("Attachment bytes do not match their publication digest.", "ATTACHMENT_CORRUPT", nil)
	}
	return publishStagedObject(root, target, staged)
}

// StreamedImmutableObject is the digest and byte count of a streamed object.
type StreamedImmutableObject struct {
	SHA256 string
	Bytes  int
}

// PublishImmutableObjectStream streams one object into staging, then
// publishes it at a digest-derived target.
func PublishImmutableObjectStream(ctx context.Context, root string, data io.Reader, targetFor func(sha256 string, bytes int) string) (StreamedImmutableObject, error) {
	staged, err := stageImmutableObject(ctx, root, data)
	if err != nil {
		return StreamedImmutableObject{}, err
	}
	if err := publishStagedObject(root, targetFor(staged.sha256, staged.bytes), staged); err != nil {
		return StreamedImmutableObject{}, err
	}
	return StreamedImmutableObject{SHA256: staged.sha256, Bytes: staged.bytes}, nil
}

// PublishImmutableAlias publishes another durable hard-link name for an
// existing immutable object.
func PublishImmutableAlias(root, source, target, sum string) error {
	parent := filepath.Dir(target)
	absRoot, _ := filepath.Abs(root)
	boundary, err := ensureDurableHome(filepath.Dir(filepath.Dir(absRoot)))
	if err != nil {
		return writeFailed(err)
	}
	if err := ensureDurableDirectory(parent, boundary); err != nil {
		return writeFailed(err)
	}
	if err := os.Link(source, target); err != nil {
		if !errors.Is(err, fs.ErrExist) {
			return writeFailed(err)
		}
		existing, err := digestFile(target)
		if err != nil {
			return writeFailed(err)
		}
		if existing != sum {
			return attachment.NewAttachmentError("Stored attachment failed integrity verification.", "ATTACHMENT_CORRUPT", nil)
		}
	}
	if err := fsmode.MakeReadOnly(target); err != nil {
		return writeFailed(err)
	}
	return writeFailed0(syncUpTo(parent, absRoot))
}

func writeFailed0(err error) error {
	if err == nil {
		return nil
	}
	return writeFailed(err)
}

func syncUpTo(parent, stop string) error {
	for level := parent; level != stop; level = filepath.Dir(level) {
		if err := syncDirectory(level); err != nil {
			return err
		}
		if filepath.Dir(level) == level {
			break
		}
	}
	return nil
}

type stagedObject struct {
	path, boundary, sha256 string
	bytes                  int
}

type sliceReader struct{ data []byte }

func (r *sliceReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

func bytesReader(data []byte) io.Reader { return &sliceReader{data} }

func ctxErr(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return nil
}

func stageImmutableObject(ctx context.Context, root string, data io.Reader) (stagedObject, error) {
	staging := filepath.Join(root, "tmp")
	absRoot, _ := filepath.Abs(root)
	boundary, err := ensureDurableHome(filepath.Dir(filepath.Dir(absRoot)))
	if err != nil {
		return stagedObject{}, writeFailed(err)
	}
	if err := ensureDurableDirectory(staging, boundary); err != nil {
		return stagedObject{}, writeFailed(err)
	}
	temporary := filepath.Join(staging, randomUUID())
	staged, err := func() (stagedObject, error) {
		handle, err := os.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return stagedObject{}, err
		}
		defer handle.Close()
		hash := sha256.New()
		total := 0
		buffer := make([]byte, 1<<16)
		for {
			if err := ctxErr(ctx); err != nil {
				return stagedObject{}, err
			}
			n, readErr := data.Read(buffer)
			if n > 0 {
				if _, err := handle.Write(buffer[:n]); err != nil {
					return stagedObject{}, err
				}
				hash.Write(buffer[:n])
				total += n
			}
			if readErr == io.EOF {
				break
			}
			if readErr != nil {
				return stagedObject{}, readErr
			}
		}
		if err := ctxErr(ctx); err != nil {
			return stagedObject{}, err
		}
		if err := handle.Sync(); err != nil {
			return stagedObject{}, err
		}
		if err := ctxErr(ctx); err != nil {
			return stagedObject{}, err
		}
		if err := handle.Close(); err != nil {
			return stagedObject{}, err
		}
		return stagedObject{path: temporary, boundary: boundary, sha256: hex.EncodeToString(hash.Sum(nil)), bytes: total}, nil
	}()
	if err != nil {
		_ = removeTemporary(temporary)
		if ctxErr(ctx) != nil {
			return stagedObject{}, err
		}
		return stagedObject{}, writeFailed(err)
	}
	return staged, nil
}

func publishStagedObject(root, target string, staged stagedObject) error {
	parent := filepath.Dir(target)
	absRoot, _ := filepath.Abs(root)
	err := func() error {
		if err := ensureDurableDirectory(parent, staged.boundary); err != nil {
			return err
		}
		if err := os.Link(staged.path, target); err != nil {
			if !errors.Is(err, fs.ErrExist) {
				return err
			}
			existing, err := digestFile(target)
			if err != nil {
				return err
			}
			if existing != staged.sha256 {
				return attachment.NewAttachmentError("Stored attachment failed integrity verification.", "ATTACHMENT_CORRUPT", nil)
			}
		}
		if err := os.Remove(staged.path); err != nil {
			return err
		}
		if err := fsmode.MakeReadOnly(target); err != nil {
			return err
		}
		return syncUpTo(parent, absRoot)
	}()
	if err != nil {
		_ = removeTemporary(staged.path)
		return writeFailed(err)
	}
	return nil
}

func digestFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func removeTemporary(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// SaveImageFile decodes and normalizes one image once, then publishes it.
func SaveImageFile(root string, input attachment.SaveImageAttachment, limits attachment.ImageAttachmentLimits, policy NormalizationPolicy) (attachment.ImageAttachmentRef, error) {
	prepared, err := PrepareImageFile(input, limits, policy)
	if err != nil {
		return attachment.ImageAttachmentRef{}, err
	}
	return CommitPreparedImageFile(root, prepared)
}

// ReadImageFile reads and verifies one content-addressed image.
func ReadImageFile(ctx context.Context, root string, ref attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
	if err := ctxErr(ctx); err != nil {
		return attachment.StoredImageAttachment{}, err
	}
	sum, err := ensureReference(ref)
	if err != nil {
		return attachment.StoredImageAttachment{}, err
	}
	path, _ := NormalizedImagePath(root, ref)
	data, err := os.ReadFile(path)
	if err != nil {
		if err := ctxErr(ctx); err != nil {
			return attachment.StoredImageAttachment{}, err
		}
		if errors.Is(err, fs.ErrNotExist) {
			return attachment.StoredImageAttachment{}, attachment.NewAttachmentError("Attachment object is missing.", "ATTACHMENT_NOT_FOUND", nil)
		}
		return attachment.StoredImageAttachment{}, attachment.NewAttachmentError("Unable to read image attachment.", "ATTACHMENT_READ_FAILED", err)
	}
	if err := ctxErr(ctx); err != nil {
		return attachment.StoredImageAttachment{}, err
	}
	if digest(data) != sum {
		return attachment.StoredImageAttachment{}, attachment.NewAttachmentError("Stored attachment failed integrity verification.", "ATTACHMENT_CORRUPT", nil)
	}
	metadata, err := ProbeImage(data)
	if err != nil {
		return attachment.StoredImageAttachment{}, err
	}
	if err := ctxErr(ctx); err != nil {
		return attachment.StoredImageAttachment{}, err
	}
	if metadata.MediaType != ref.MediaType || len(data) != ref.Bytes || metadata.Width != ref.Width || metadata.Height != ref.Height {
		return attachment.StoredImageAttachment{}, attachment.NewAttachmentError("Stored attachment metadata does not match its reference.", "ATTACHMENT_CORRUPT", nil)
	}
	return attachment.StoredImageAttachment{Ref: ref, Data: data}, nil
}
