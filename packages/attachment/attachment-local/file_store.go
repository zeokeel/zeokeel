// Port of DSH packages/attachment/attachment-local/src/file-store.ts.
//
// Verbatim content-addressed local file storage: canonical objects under
// `file-objects/<aa>/<sha256>` and a hard-link alias per display name under
// `files/<aa>/<sha256>/<name>`.

package attachmentlocal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
)

var windowsReserved = regexp.MustCompile(`[<>:"|?*]`)

func trimTrailingDotsSpaces(value string) string { return strings.TrimRight(value, ". ") }

func isWindowsDeviceName(name string) bool {
	stem := name
	if dot := strings.IndexByte(name, '.'); dot >= 0 {
		stem = name[:dot]
	}
	stem = strings.ToLower(trimTrailingDotsSpaces(stem))
	switch stem {
	case "con", "prn", "aux", "nul":
		return true
	}
	return len(stem) == 4 && (strings.HasPrefix(stem, "com") || strings.HasPrefix(stem, "lpt")) && stem[3] >= '1' && stem[3] <= '9'
}

func utf8Prefix(value string, maxBytes int) string {
	value = strings.ToValidUTF8(value, "�")
	total := 0
	for i, r := range value {
		n := utf8.RuneLen(r)
		if total+n > maxBytes {
			return value[:i]
		}
		total += n
	}
	return value
}

// FileLeafName sanitizes one caller display name into a safe stored leaf
// name (nil means absent).
func FileLeafName(value *string) string {
	if value == nil {
		return "file"
	}
	clean := controlChars.ReplaceAllString(lastSeparatorLeaf(*value), "")
	clean = trimTrailingDotsSpaces(jsTrim(windowsReserved.ReplaceAllString(clean, "_")))
	if isWindowsDeviceName(clean) {
		clean = "_" + clean
	}
	clean = trimTrailingDotsSpaces(utf8Prefix(clean, 255))
	if clean == "" || clean == "." || clean == ".." {
		return "file"
	}
	return clean
}

func ensureFileReference(ref attachment.FileAttachmentRef) (string, error) {
	match := idPattern.FindStringSubmatch(string(ref.AttachmentID))
	if match == nil || ref.Name != FileLeafName(&ref.Name) {
		return "", attachment.NewAttachmentError("File attachment reference is invalid.", "INVALID_ATTACHMENT_REF", nil)
	}
	return match[1], nil
}

// StoredFilePath derives the absolute path of one stored file alias.
func StoredFilePath(root string, ref attachment.FileAttachmentRef) (string, error) {
	sum, err := ensureFileReference(ref)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "files", sum[:2], sum, ref.Name), nil
}

func storedFileObjectPath(root, sum string) string {
	return filepath.Join(root, "file-objects", sum[:2], sum)
}

// SaveFileVerbatim commits one file byte-for-byte below root.
func SaveFileVerbatim(root string, input attachment.SaveFileAttachment) (attachment.FileAttachmentRef, error) {
	sum := digest(input.Data)
	ref := attachment.FileAttachmentRef{AttachmentID: attachment.AttachmentID("sha256:" + sum), Name: FileLeafName(input.Name), Bytes: len(input.Data)}
	objectPath := storedFileObjectPath(root, sum)
	if err := PublishImmutableObject(root, objectPath, input.Data, sum); err != nil {
		return attachment.FileAttachmentRef{}, err
	}
	alias, err := StoredFilePath(root, ref)
	if err != nil {
		return attachment.FileAttachmentRef{}, err
	}
	if err := PublishImmutableAlias(root, objectPath, alias, sum); err != nil {
		return attachment.FileAttachmentRef{}, err
	}
	return ref, nil
}

// SaveFileStreamVerbatim commits one file from bounded chunks below root.
func SaveFileStreamVerbatim(root string, input attachment.SaveFileStreamAttachment) (attachment.FileAttachmentRef, error) {
	name := FileLeafName(input.Name)
	stored, err := PublishImmutableObjectStream(input.Signal, root, input.Data, func(sum string, _ int) string {
		return storedFileObjectPath(root, sum)
	})
	if err != nil {
		return attachment.FileAttachmentRef{}, err
	}
	ref := attachment.FileAttachmentRef{AttachmentID: attachment.AttachmentID("sha256:" + stored.SHA256), Name: name, Bytes: stored.Bytes}
	if err := ctxErr(input.Signal); err != nil {
		return attachment.FileAttachmentRef{}, err
	}
	alias, err := StoredFilePath(root, ref)
	if err != nil {
		return attachment.FileAttachmentRef{}, err
	}
	if err := PublishImmutableAlias(root, storedFileObjectPath(root, stored.SHA256), alias, stored.SHA256); err != nil {
		return attachment.FileAttachmentRef{}, err
	}
	if err := ctxErr(input.Signal); err != nil {
		return attachment.FileAttachmentRef{}, err
	}
	return ref, nil
}

// verifyingReader yields stored bytes and verifies count and digest at EOF.
type verifyingReader struct {
	ctx   context.Context
	file  *os.File
	hash  hash.Hash
	bytes int
	ref   attachment.FileAttachmentRef
	sum   string
	err   error
}

func (r *verifyingReader) Read(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	if err := ctxErr(r.ctx); err != nil {
		r.err = err
		return 0, err
	}
	n, err := r.file.Read(p)
	if n > 0 {
		r.hash.Write(p[:n])
		r.bytes += n
	}
	if err == io.EOF {
		if r.bytes != r.ref.Bytes || hex.EncodeToString(r.hash.Sum(nil)) != r.sum {
			r.err = attachment.NewAttachmentError("Stored file attachment failed integrity verification.", "ATTACHMENT_CORRUPT", nil)
			return n, r.err
		}
		r.err = io.EOF
		return n, io.EOF
	}
	if err != nil {
		r.err = attachment.NewAttachmentError("Unable to read file attachment.", "ATTACHMENT_READ_FAILED", err)
		return n, r.err
	}
	return n, nil
}

func (r *verifyingReader) Close() error { return r.file.Close() }

// ReadFileStreamVerbatim opens one stored file for verified streaming.
func ReadFileStreamVerbatim(ctx context.Context, root string, ref attachment.FileAttachmentRef) (io.ReadCloser, error) {
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	sum, err := ensureFileReference(ref)
	if err != nil {
		return nil, err
	}
	path, _ := StoredFilePath(root, ref)
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, attachment.NewAttachmentError("File attachment object is missing.", "ATTACHMENT_NOT_FOUND", nil)
		}
		return nil, attachment.NewAttachmentError("Unable to read file attachment.", "ATTACHMENT_READ_FAILED", err)
	}
	return &verifyingReader{ctx: ctx, file: file, hash: sha256.New(), ref: ref, sum: sum}, nil
}
