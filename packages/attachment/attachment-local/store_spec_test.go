// Port of DSH packages/attachment/attachment-local/tests/store.spec.ts.
//
// The immutable-publication protocol has no image-codec dependency (the one
// normalization case uses a Sharp-free 4x4 PNG). DSH mocks `node:fs/promises`
// to observe the fsync order and the read signal; Go cannot intercept
// os.Open/os.ReadFile, so this port replaces those two mocks with the
// `syncDirectory` seam and the context cause of ReadImageFile, noted per case.

package attachmentlocal

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
)

// specStoreLimits is the spec's LIMITS constant.
var specStoreLimits = attachment.ImageAttachmentLimits{
	MaxImageBytes:        1024,
	MaxImagesPerMessage:  2,
	MaxMessageImageBytes: 2048,
	MaxImagePixels:       16,
	MaxImageDimension:    2000,
	MediaTypes: []attachment.ImageMediaType{
		attachment.MediaPNG, attachment.MediaJPEG, attachment.MediaWebP, attachment.MediaGIF,
	},
}

// specStorePolicy is the spec's POLICY constant.
var specStorePolicy = NormalizationPolicy{MaxPixels: 2048 * 2048, MaxDimension: 8192, MaxBytes: 1024 * 1024}

// specStoreRoot is DSH's `root`: a fresh `<tmp>/attachments/v1`.
func specStoreRoot(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "attachments", "v1")
}

// specParentChain mirrors DSH's `parentChainToRoot`.
func specParentChain(t *testing.T, path string) []string {
	t.Helper()
	absolute, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	parents := []string{}
	for level := absolute; ; {
		parent := filepath.Dir(level)
		if parent == level {
			break
		}
		parents = append(parents, parent)
		level = parent
	}
	return parents
}

// TestSpecStoreSyncsAncestorsToDurableBoundary is store.spec.ts "syncs every
// object ancestor up to the durable boundary before returning". DSH records the
// directories opened for fsync with a node:fs mock; the Go port records the
// same sequence through the syncDirectory seam and asserts the contract: the
// process first proves the harness home durable up to the filesystem root, and
// the publication finally syncs the object's bucket and its parent.
func TestSpecStoreSyncsAncestorsToDurableBoundary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory fsync is a Unix publication step (D13 environment)")
	}
	storageRoot := specStoreRoot(t)
	home := filepath.Dir(filepath.Dir(storageRoot))
	var synced []string
	original := syncDirectory
	syncDirectory = func(path string) error {
		synced = append(synced, path)
		return original(path)
	}
	defer func() { syncDirectory = original }()

	data := specFlatPNG(t, 1, 1, false)
	if _, err := SaveImageFile(storageRoot, attachment.SaveImageAttachment{Data: data, MediaType: attachment.MediaPNG}, specStoreLimits, specStorePolicy); err != nil {
		t.Fatal(err)
	}

	// The durable-boundary proof comes first: every ancestor of the harness
	// home, up to the filesystem root.
	wantPrefix := specParentChain(t, home)
	if len(synced) < len(wantPrefix) || strings.Join(synced[:len(wantPrefix)], "|") != strings.Join(wantPrefix, "|") {
		t.Fatalf("boundary proof %v", synced)
	}
	// Publication ends by syncing the settled object's bucket and its parent.
	sum := sha(data)
	bucket := filepath.Join(storageRoot, "objects", sum[:2])
	tail := synced[len(synced)-2:]
	if tail[0] != bucket || tail[1] != filepath.Join(storageRoot, "objects") {
		t.Fatalf("publication tail %v", tail)
	}
	for _, path := range synced {
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			t.Fatalf("synced a non-directory: %s (%v)", path, err)
		}
	}
	if !durableHomes[home] {
		t.Fatalf("home not registered durable: %v", durableHomes)
	}
}

// TestSpecStoreCreatesNestedHome is store.spec.ts "creates and persists a
// missing nested home directory against the filesystem root".
func TestSpecStoreCreatesNestedHome(t *testing.T) {
	storageRoot := filepath.Join(specStoreRoot(t), "home", "attachments", "v1")
	data := specFlatPNG(t, 1, 1, false)
	ref, err := SaveImageFile(storageRoot, attachment.SaveImageAttachment{Data: data, MediaType: attachment.MediaPNG}, specStoreLimits, specStorePolicy)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := ReadImageFile(context.Background(), storageRoot, ref)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Ref != ref || !bytes.Equal(stored.Data, data) {
		t.Fatalf("%+v", stored.Ref)
	}
}

// TestSpecStorePublishesPrivateObject is store.spec.ts "publishes one private
// content-addressed object and deduplicates equal bytes".
func TestSpecStorePublishesPrivateObject(t *testing.T) {
	storageRoot := specStoreRoot(t)
	data := specFlatPNG(t, 1, 1, false)
	sum := sha(data)
	first, err := SaveImageFile(storageRoot, attachment.SaveImageAttachment{
		Data: data, MediaType: attachment.MediaPNG, Name: ptr("/private/tmp/pixel.png"),
	}, specStoreLimits, specStorePolicy)
	if err != nil {
		t.Fatal(err)
	}
	second, err := SaveImageFile(storageRoot, attachment.SaveImageAttachment{Data: data, MediaType: attachment.MediaPNG}, specStoreLimits, specStorePolicy)
	if err != nil {
		t.Fatal(err)
	}
	if string(first.AttachmentID) != "sha256:"+sum || first.MediaType != attachment.MediaPNG ||
		first.Bytes != len(data) || first.Width != 1 || first.Height != 1 ||
		first.Name == nil || *first.Name != "pixel.png" || first.OriginalDimensions != nil {
		t.Fatalf("%+v", first)
	}
	if second.AttachmentID != first.AttachmentID {
		t.Fatalf("deduplicated id %s", second.AttachmentID)
	}
	object := filepath.Join(storageRoot, "objects", sum[:2], sum)
	if on, err := os.ReadFile(object); err != nil || !bytes.Equal(on, data) {
		t.Fatalf("object %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(object)
		if err != nil || info.Mode().Perm() != 0o400 {
			t.Fatalf("object mode %v %v", info.Mode(), err)
		}
		bucket, err := os.Stat(filepath.Join(storageRoot, "objects", sum[:2]))
		if err != nil || bucket.Mode().Perm() != 0o700 {
			t.Fatalf("bucket mode %v %v", bucket.Mode(), err)
		}
	}
	if err := os.Chmod(object, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveImageFile(storageRoot, attachment.SaveImageAttachment{Data: data, MediaType: attachment.MediaPNG}, specStoreLimits, specStorePolicy); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(object)
		if err != nil || info.Mode().Perm() != 0o400 {
			t.Fatalf("re-published mode %v %v", info.Mode(), err)
		}
	}
	stored, err := ReadImageFile(context.Background(), storageRoot, first)
	if err != nil || stored.Ref != first || !bytes.Equal(stored.Data, data) {
		t.Fatalf("read %v", err)
	}
}

// TestSpecStoreRejectsMismatchedMetadata is store.spec.ts "rejects supplied
// metadata that differs from stored bytes" (media type, bytes, width, height).
func TestSpecStoreRejectsMismatchedMetadata(t *testing.T) {
	storageRoot := specStoreRoot(t)
	data := specFlatPNG(t, 1, 1, false)
	saved, err := SaveImageFile(storageRoot, attachment.SaveImageAttachment{Data: data, MediaType: attachment.MediaPNG}, specStoreLimits, specStorePolicy)
	if err != nil {
		t.Fatal(err)
	}
	mismatches := []struct {
		name   string
		mutate func(*attachment.ImageAttachmentRef)
	}{
		{"mediaType", func(ref *attachment.ImageAttachmentRef) { ref.MediaType = attachment.MediaJPEG }},
		{"bytes", func(ref *attachment.ImageAttachmentRef) { ref.Bytes = len(data) + 1 }},
		{"width", func(ref *attachment.ImageAttachmentRef) { ref.Width = 2 }},
		{"height", func(ref *attachment.ImageAttachmentRef) { ref.Height = 2 }},
	}
	for _, mismatch := range mismatches {
		ref := saved
		mismatch.mutate(&ref)
		if _, err := ReadImageFile(context.Background(), storageRoot, ref); attachment.CodeOf(err) != "ATTACHMENT_CORRUPT" {
			t.Fatalf("%s: code %q (%v)", mismatch.name, attachment.CodeOf(err), err)
		}
	}
}

// TestSpecStorePreservesSuppliedDisplayFields is store.spec.ts "preserves
// supplied display fields while verifying stored image facts".
func TestSpecStorePreservesSuppliedDisplayFields(t *testing.T) {
	storageRoot := specStoreRoot(t)
	data := specFlatPNG(t, 1, 1, false)
	saved, err := SaveImageFile(storageRoot, attachment.SaveImageAttachment{Data: data, MediaType: attachment.MediaPNG}, specStoreLimits, specStorePolicy)
	if err != nil {
		t.Fatal(err)
	}
	supplied := saved
	supplied.Name = ptr("display.png")
	supplied.OriginalDimensions = &attachment.Dimensions{Width: 8, Height: 8}
	stored, err := ReadImageFile(context.Background(), storageRoot, supplied)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Ref != supplied || !bytes.Equal(stored.Data, data) {
		t.Fatalf("%+v", stored.Ref)
	}
}

// TestSpecStoreRejectsDigestMismatchOnPublish is store.spec.ts "rejects
// publication when the supplied digest does not match the staged bytes".
func TestSpecStoreRejectsDigestMismatchOnPublish(t *testing.T) {
	storageRoot := specStoreRoot(t)
	target := filepath.Join(storageRoot, "objects", "00", "mismatch")
	if err := PublishImmutableObject(storageRoot, target, []byte{1}, strings.Repeat("0", 64)); attachment.CodeOf(err) != "ATTACHMENT_CORRUPT" {
		t.Fatalf("code %q (%v)", attachment.CodeOf(err), err)
	}
	entries, err := os.ReadDir(filepath.Join(storageRoot, "tmp"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("staging %v %v", entries, err)
	}
}

// TestSpecStorePublishesOnWindows is store.spec.ts "publishes a new object on
// Windows" (the case DSH runs only there).
func TestSpecStorePublishesOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows publication semantics require a Windows host (D13 environment)")
	}
	storageRoot := specStoreRoot(t)
	data := specFlatPNG(t, 1, 1, false)
	ref, err := SaveImageFile(storageRoot, attachment.SaveImageAttachment{Data: data, MediaType: attachment.MediaPNG}, specStoreLimits, specStorePolicy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReadImageFile(context.Background(), storageRoot, ref); err != nil {
		t.Fatal(err)
	}
}

// TestSpecStoreStoresNormalizedOversizedSource is store.spec.ts "stores the
// normalized image of an oversized source and reads it back verified".
func TestSpecStoreStoresNormalizedOversizedSource(t *testing.T) {
	storageRoot := specStoreRoot(t)
	oversized := specFlatPNG(t, 4, 4, false)
	limits := specStoreLimits
	limits.MaxImagePixels = 64
	policy := NormalizationPolicy{MaxPixels: specStorePolicy.MaxPixels, MaxDimension: 2, MaxBytes: specStorePolicy.MaxBytes}
	saved, err := SaveImageFile(storageRoot, attachment.SaveImageAttachment{
		Data: oversized, MediaType: attachment.MediaPNG, Name: ptr("big.png"),
	}, limits, policy)
	if err != nil {
		t.Fatal(err)
	}
	if saved.MediaType != attachment.MediaJPEG || saved.Width != 2 || saved.Height != 2 ||
		saved.Name == nil || *saved.Name != "big.png" ||
		saved.OriginalDimensions == nil || *saved.OriginalDimensions != (attachment.Dimensions{Width: 4, Height: 4}) {
		t.Fatalf("%+v", saved)
	}
	if saved.Bytes == len(oversized) {
		t.Fatal("stored the oversized source verbatim")
	}
	stored, err := ReadImageFile(context.Background(), storageRoot, saved)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Data) != saved.Bytes {
		t.Fatalf("%d bytes", len(stored.Data))
	}
	if string(saved.AttachmentID) != "sha256:"+sha(stored.Data) {
		t.Fatal("id does not hash the stored bytes")
	}
}

// TestSpecStoreKeepsAdmittedHistoryReadable is store.spec.ts "keeps admitted
// history readable after deployment limits become stricter".
func TestSpecStoreKeepsAdmittedHistoryReadable(t *testing.T) {
	storageRoot := specStoreRoot(t)
	data := specFlatPNG(t, 1, 1, false)
	ref, err := SaveImageFile(storageRoot, attachment.SaveImageAttachment{Data: data, MediaType: attachment.MediaPNG}, specStoreLimits, specStorePolicy)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := ReadImageFile(context.Background(), storageRoot, ref)
	if err != nil || stored.Ref != ref || !bytes.Equal(stored.Data, data) {
		t.Fatalf("read %v", err)
	}
}

// TestSpecStorePreservesReadCancellation is store.spec.ts "forwards read
// cancellation to the filesystem and preserves its reason". DSH asserts the
// signal reaches `readFile` through its node:fs mock; Go asserts the observable
// contract instead: a live context reads, an aborted one returns its cause.
func TestSpecStorePreservesReadCancellation(t *testing.T) {
	storageRoot := specStoreRoot(t)
	data := specFlatPNG(t, 1, 1, false)
	ref, err := SaveImageFile(storageRoot, attachment.SaveImageAttachment{Data: data, MediaType: attachment.MediaPNG}, specStoreLimits, specStorePolicy)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	stored, err := ReadImageFile(ctx, storageRoot, ref)
	if err != nil || !bytes.Equal(stored.Data, data) {
		t.Fatalf("read %v", err)
	}
	cancellation := errors.New("attachment read cancelled")
	cancel(cancellation)
	if _, err := ReadImageFile(ctx, storageRoot, ref); !errors.Is(err, cancellation) {
		t.Fatalf("cancelled read: %v", err)
	}
}

// TestSpecStoreRejectsMalformedAndOverLimit is store.spec.ts "rejects malformed
// bytes, mismatched declarations, byte limits, and decoded-pixel limits".
func TestSpecStoreRejectsMalformedAndOverLimit(t *testing.T) {
	storageRoot := specStoreRoot(t)
	data := specFlatPNG(t, 1, 1, false)
	cases := []struct {
		name     string
		input    attachment.SaveImageAttachment
		limits   attachment.ImageAttachmentLimits
		wantCode string
	}{
		{"empty", attachment.SaveImageAttachment{MediaType: attachment.MediaPNG}, specStoreLimits, "INVALID_IMAGE"},
		{"garbage", attachment.SaveImageAttachment{Data: []byte{1, 2, 3}, MediaType: attachment.MediaPNG}, specStoreLimits, "INVALID_IMAGE"},
		{"declared type", attachment.SaveImageAttachment{Data: data, MediaType: attachment.MediaJPEG}, specStoreLimits, "IMAGE_TYPE_MISMATCH"},
		{"byte limit", attachment.SaveImageAttachment{Data: data, MediaType: attachment.MediaPNG}, specStoreLimits, "IMAGE_TOO_LARGE"},
		{"pixel limit", attachment.SaveImageAttachment{Data: specFlatPNG(t, 5, 5, false), MediaType: attachment.MediaPNG}, specStoreLimits, "IMAGE_TOO_MANY_PIXELS"},
		{"side limit", attachment.SaveImageAttachment{Data: specFlatPNG(t, 5, 5, false), MediaType: attachment.MediaPNG}, specStoreLimits, "IMAGE_DIMENSION_TOO_LARGE"},
	}
	for index := range cases {
		if cases[index].name == "byte limit" {
			cases[index].limits.MaxImageBytes = 1
		}
		if cases[index].name == "side limit" {
			cases[index].limits.MaxImagePixels = 25
			cases[index].limits.MaxImageDimension = 4
		}
	}
	for _, test := range cases {
		if _, err := SaveImageFile(storageRoot, test.input, test.limits, specStorePolicy); attachment.CodeOf(err) != test.wantCode {
			t.Fatalf("%s: code %q (%v)", test.name, attachment.CodeOf(err), err)
		}
	}
	unnamed, err := SaveImageFile(storageRoot, attachment.SaveImageAttachment{
		Data: data, MediaType: attachment.MediaPNG, Name: ptr("\u0000"),
	}, specStoreLimits, specStorePolicy)
	if err != nil {
		t.Fatal(err)
	}
	if unnamed.Name != nil {
		t.Fatalf("name %q", *unnamed.Name)
	}
}

// TestSpecStoreFailsClosed is store.spec.ts "fails closed when an object is
// missing, corrupted, or addressed by an invalid reference".
func TestSpecStoreFailsClosed(t *testing.T) {
	storageRoot := specStoreRoot(t)
	data := specFlatPNG(t, 1, 1, false)
	ref, err := SaveImageFile(storageRoot, attachment.SaveImageAttachment{Data: data, MediaType: attachment.MediaPNG}, specStoreLimits, specStorePolicy)
	if err != nil {
		t.Fatal(err)
	}
	sum := strings.TrimPrefix(string(ref.AttachmentID), "sha256:")
	object := filepath.Join(storageRoot, "objects", sum[:2], sum)
	if err := os.Chmod(object, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(object, []byte{1, 2, 3}, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadImageFile(context.Background(), storageRoot, ref); attachment.CodeOf(err) != "ATTACHMENT_CORRUPT" {
		t.Fatalf("corrupt: code %q (%v)", attachment.CodeOf(err), err)
	}
	broken := ref
	broken.AttachmentID = attachment.AttachmentID("bad")
	if _, err := ReadImageFile(context.Background(), storageRoot, broken); attachment.CodeOf(err) != "INVALID_ATTACHMENT_REF" {
		t.Fatalf("invalid ref: code %q (%v)", attachment.CodeOf(err), err)
	}

	missingRoot := specStoreRoot(t)
	if err := os.MkdirAll(missingRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadImageFile(context.Background(), missingRoot, ref); attachment.CodeOf(err) != "ATTACHMENT_NOT_FOUND" {
		t.Fatalf("missing: code %q (%v)", attachment.CodeOf(err), err)
	}

	unreadableRoot := specStoreRoot(t)
	target := filepath.Join(unreadableRoot, "objects", sum[:2], sum)
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadImageFile(context.Background(), unreadableRoot, ref); attachment.CodeOf(err) != "ATTACHMENT_READ_FAILED" {
		t.Fatalf("unreadable: code %q (%v)", attachment.CodeOf(err), err)
	}
}

// TestSpecStoreRejectsConflictingObjects is store.spec.ts "rejects conflicting
// existing objects and reference metadata mismatches".
func TestSpecStoreRejectsConflictingObjects(t *testing.T) {
	storageRoot := specStoreRoot(t)
	data := specFlatPNG(t, 1, 1, false)
	sum := sha(data)
	target := filepath.Join(storageRoot, "objects", sum[:2], sum)
	if err := os.MkdirAll(filepath.Join(storageRoot, "objects", sum[:2]), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte{1, 2, 3}, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveImageFile(storageRoot, attachment.SaveImageAttachment{Data: data, MediaType: attachment.MediaPNG}, specStoreLimits, specStorePolicy); attachment.CodeOf(err) != "ATTACHMENT_CORRUPT" {
		t.Fatalf("conflict: code %q (%v)", attachment.CodeOf(err), err)
	}
	if err := os.WriteFile(target, data, 0o600); err != nil {
		t.Fatal(err)
	}
	ref, err := SaveImageFile(storageRoot, attachment.SaveImageAttachment{Data: data, MediaType: attachment.MediaPNG}, specStoreLimits, specStorePolicy)
	if err != nil {
		t.Fatal(err)
	}
	mismatch := ref
	mismatch.Width = ref.Width + 1
	if _, err := ReadImageFile(context.Background(), storageRoot, mismatch); attachment.CodeOf(err) != "ATTACHMENT_CORRUPT" {
		t.Fatalf("metadata: code %q (%v)", attachment.CodeOf(err), err)
	}
}

// TestSpecStoreMapsPublicationFailures is store.spec.ts "maps unexpected
// publication failures to a stable storage error".
func TestSpecStoreMapsPublicationFailures(t *testing.T) {
	storageRoot := specStoreRoot(t)
	data := specFlatPNG(t, 1, 1, false)
	sum := sha(data)
	if err := os.MkdirAll(filepath.Join(storageRoot, "objects", sum[:2], sum), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveImageFile(storageRoot, attachment.SaveImageAttachment{Data: data, MediaType: attachment.MediaPNG}, specStoreLimits, specStorePolicy); attachment.CodeOf(err) != "ATTACHMENT_WRITE_FAILED" {
		t.Fatalf("code %q (%v)", attachment.CodeOf(err), err)
	}
}

// TestSpecStoreRejectsChangedPreparedBytes is store.spec.ts "rejects prepared
// bytes that no longer match their content-addressed reference".
func TestSpecStoreRejectsChangedPreparedBytes(t *testing.T) {
	storageRoot := specStoreRoot(t)
	data := specFlatPNG(t, 1, 1, false)
	prepared, err := PrepareImageFile(attachment.SaveImageAttachment{Data: data, MediaType: attachment.MediaPNG}, specStoreLimits, specStorePolicy)
	if err != nil {
		t.Fatal(err)
	}
	tampered := prepared
	tampered.Data = append(append([]byte{}, prepared.Data...), 0)
	if _, err := CommitPreparedImageFile(storageRoot, tampered); attachment.CodeOf(err) != "ATTACHMENT_CORRUPT" {
		t.Fatalf("code %q (%v)", attachment.CodeOf(err), err)
	}
}
