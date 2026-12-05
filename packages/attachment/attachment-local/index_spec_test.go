// Port of DSH packages/attachment/attachment-local/tests/index.spec.ts.
//
// The service boundary (defaults, config validation, batch commit order,
// validate-without-persisting) has no image-codec dependency except for the
// 16-bit PNG admission case, which uses the Sharp-free fixture set.

package attachmentlocal

import (
	"bytes"
	"context"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// TestSpecIndexResolvesDefaults is index.spec.ts "resolves every omitted
// admission limit explicitly".
func TestSpecIndexResolvesDefaults(t *testing.T) {
	store, err := NewLocalAttachmentStore(Config{})
	if err != nil {
		t.Fatal(err)
	}
	if DefaultMaxImageBytes != 50*1024*1024 || DefaultMaxImagesPerMessage != 20 ||
		DefaultMaxMessageImageBytes != 200*1024*1024 || DefaultMaxImagePixels != 64_000_000 ||
		DefaultMaxImageDimension != 65_535 {
		t.Fatal("default constants changed")
	}
	limits := store.ImageLimits()
	if limits.MaxImageBytes != DefaultMaxImageBytes ||
		limits.MaxImagesPerMessage != DefaultMaxImagesPerMessage ||
		limits.MaxMessageImageBytes != DefaultMaxMessageImageBytes ||
		limits.MaxImagePixels != DefaultMaxImagePixels ||
		limits.MaxImageDimension != DefaultMaxImageDimension ||
		strings.Join(mediaTypeStrings(limits.MediaTypes), ",") != "image/png,image/jpeg,image/webp,image/gif" {
		t.Fatalf("%+v", limits)
	}
	if store.NormalizationPolicy != (NormalizationPolicy{
		MaxPixels:    DefaultNormalizedImageMaxPixels,
		MaxDimension: DefaultNormalizedImageMaxDimension,
		MaxBytes:     DefaultNormalizedImageMaxBytes,
	}) {
		t.Fatalf("%+v", store.NormalizationPolicy)
	}
	if store.ImageCompressionConcurrency() != DefaultImageCompressionConcurrency {
		t.Fatalf("concurrency %d", store.ImageCompressionConcurrency())
	}
	ref := attachment.ImageAttachmentRef{
		AttachmentID: attachment.AttachmentID("sha256:" + strings.Repeat("a", 64)),
		MediaType:    attachment.MediaPNG, Bytes: 1, Width: 1, Height: 1,
	}
	path, ok, err := store.ImageHostPath(ref)
	if err != nil || !ok || path != filepath.Join(store.Root, "objects", "aa", strings.Repeat("a", 64)) {
		t.Fatalf("host path %q %v %v", path, ok, err)
	}
	broken := ref
	broken.AttachmentID = attachment.AttachmentID("invalid")
	if _, _, err := store.ImageHostPath(broken); attachment.CodeOf(err) != "INVALID_ATTACHMENT_REF" {
		t.Fatalf("invalid ref: code %q (%v)", attachment.CodeOf(err), err)
	}
}

func mediaTypeStrings(values []attachment.ImageMediaType) []string {
	out := make([]string, len(values))
	for i, value := range values {
		out[i] = string(value)
	}
	return out
}

// TestSpecIndexValidatesConcurrency is index.spec.ts "resolves and validates the
// instance image-compression concurrency". Go has no separate "explicit zero"
// in a value struct, so zero means unset for programmatic construction; the
// schema path rejects an explicit 0 exactly as DSH's Config does.
func TestSpecIndexValidatesConcurrency(t *testing.T) {
	store, err := NewLocalAttachmentStore(Config{ImageCompressionConcurrency: 1})
	if err != nil || store.ImageCompressionConcurrency() != 1 {
		t.Fatalf("%d %v", store.ImageCompressionConcurrency(), err)
	}
	for _, value := range []int{9, -1} {
		if _, err := NewLocalAttachmentStore(Config{ImageCompressionConcurrency: value}); err == nil ||
			!strings.Contains(err.Error(), "imageCompressionConcurrency must be an integer from 1 through 8") {
			t.Fatalf("%d: %v", value, err)
		}
	}
	for _, value := range []any{0, 1.5, 9} {
		if _, err := schemastery.Parse[Config](ConfigSchema, map[string]any{"imageCompressionConcurrency": value}); err == nil {
			t.Fatalf("schema accepted %v", value)
		}
	}
}

// TestSpecIndexValidatesResizeControls is index.spec.ts "validates request-image
// shrink controls in both schema and programmatic construction".
func TestSpecIndexValidatesResizeControls(t *testing.T) {
	programmatic := []struct {
		name  string
		value float64
		field string
	}{
		{"minShrinkFactor 1", 1, "requestImageMinShrinkFactor"},
		{"minShrinkFactor +Inf", math.Inf(1), "requestImageMinShrinkFactor"},
		{"minShrinkFactor NaN", math.NaN(), "requestImageMinShrinkFactor"},
		{"byteHeadroom 1.1", 1.1, "requestImageByteHeadroom"},
		{"byteHeadroom +Inf", math.Inf(1), "requestImageByteHeadroom"},
		{"byteHeadroom NaN", math.NaN(), "requestImageByteHeadroom"},
	}
	for _, test := range programmatic {
		config := Config{}
		if test.field == "requestImageMinShrinkFactor" {
			config.RequestImageMinShrinkFactor = test.value
		} else {
			config.RequestImageByteHeadroom = test.value
		}
		if _, err := NewLocalAttachmentStore(config); err == nil || !strings.Contains(err.Error(), test.field) {
			t.Fatalf("%s: %v", test.name, err)
		}
	}
	// The schema rejects an explicit zero, which programmatic construction
	// cannot distinguish from an omitted field (Go zero value).
	for _, field := range []string{"requestImageMinShrinkFactor", "requestImageByteHeadroom"} {
		if _, err := schemastery.Parse[Config](ConfigSchema, map[string]any{field: 0}); err == nil {
			t.Fatalf("schema accepted %s=0", field)
		}
	}
	if _, err := schemastery.Parse[Config](ConfigSchema, map[string]any{"requestImageMinShrinkFactor": 1}); err == nil {
		t.Fatalf("schema accepted minShrinkFactor=1")
	}
	if _, err := schemastery.Parse[Config](ConfigSchema, map[string]any{"requestImageByteHeadroom": 1.1}); err == nil {
		t.Fatalf("schema accepted byteHeadroom=1.1")
	}
}

// TestSpecIndexServiceBoundary is index.spec.ts "saves and reads through the
// service boundary".
func TestSpecIndexServiceBoundary(t *testing.T) {
	home := t.TempDir()
	store, err := NewLocalAttachmentStore(Config{DshHome: home})
	if err != nil {
		t.Fatal(err)
	}
	data := specFlatPNG(t, 1, 1, false)
	ref, err := store.SaveImage(attachment.SaveImageAttachment{Data: data, MediaType: attachment.MediaPNG})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := store.ReadImage(context.Background(), ref)
	if err != nil || !bytes.Equal(stored.Data, data) {
		t.Fatalf("read %v", err)
	}
	hostPath, ok, err := store.ImageHostPath(ref)
	if err != nil || !ok {
		t.Fatalf("host path %v %v", ok, err)
	}
	sum := strings.TrimPrefix(string(ref.AttachmentID), "sha256:")
	if want := filepath.Join(home, "attachments", "v1", "objects", sum[:2], sum); hostPath != want {
		t.Fatalf("host path %q", hostPath)
	}
	if on, err := os.ReadFile(hostPath); err != nil || !bytes.Equal(on, data) {
		t.Fatalf("host bytes %v", err)
	}
	if _, err := store.ReadImageRequest(context.Background(), ref,
		attachment.ImageRequestTarget{Width: 1, Height: 1, MaxImageBytes: 1024, ImageTargetBytes: 1024}); err != nil {
		t.Fatalf("request image: %v", err)
	}

	fileData := []byte{0, 1, 2, 255}
	fileRef, err := store.SaveFile(attachment.SaveFileAttachment{Data: fileData, Name: ptr("notes.bin")})
	if err != nil {
		t.Fatal(err)
	}
	filePath, ok, err := store.FileHostPath(fileRef)
	if err != nil || !ok {
		t.Fatalf("file host path %v %v", ok, err)
	}
	if !strings.Contains(filePath, filepath.Join("files", strings.TrimPrefix(string(fileRef.AttachmentID), "sha256:")[:2])) {
		t.Fatalf("file host path %q", filePath)
	}
	if on, err := os.ReadFile(filePath); err != nil || !bytes.Equal(on, fileData) {
		t.Fatalf("file bytes %v", err)
	}

	streamRef, err := store.SaveFileStream(attachment.SaveFileStreamAttachment{
		Data: bytes.NewReader(fileData), Name: ptr("stream.bin"),
	})
	if err != nil {
		t.Fatal(err)
	}
	streamPath, _, _ := store.FileHostPath(streamRef)
	if on, err := os.ReadFile(streamPath); err != nil || !bytes.Equal(on, fileData) {
		t.Fatalf("stream bytes %v", err)
	}
	reader, err := store.ReadFileStream(context.Background(), streamRef)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	streamed, err := io.ReadAll(reader)
	if err != nil || !bytes.Equal(streamed, fileData) {
		t.Fatalf("stream read %q %v", streamed, err)
	}
}

// TestSpecIndexCommitsBatchInInputOrder is index.spec.ts "commits a fully
// prepared image batch in input order".
func TestSpecIndexCommitsBatchInInputOrder(t *testing.T) {
	store, err := NewLocalAttachmentStore(Config{DshHome: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	first := specFlatPNG(t, 2, 1, false)
	second := specFlatPNG(t, 1, 2, false)
	refs, err := store.SaveImages([]attachment.SaveImageAttachment{
		{Data: first, MediaType: attachment.MediaPNG, Name: ptr("first.png")},
		{Data: second, MediaType: attachment.MediaPNG, Name: ptr("second.png")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 2 || *refs[0].Name != "first.png" || *refs[1].Name != "second.png" {
		t.Fatalf("%+v", refs)
	}
	for _, ref := range refs {
		if _, err := store.ReadImage(context.Background(), ref); err != nil {
			t.Fatal(err)
		}
	}
}

// TestSpecIndexAdmits16BitPNG is index.spec.ts "admits a 16-bit %s-channel PNG
// as an 8-bit normalized object" (channels 3 and 4).
func TestSpecIndexAdmits16BitPNG(t *testing.T) {
	for _, channels := range []int{3, 4} {
		alpha := channels == 4
		store, err := NewLocalAttachmentStore(Config{DshHome: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		source := spec16BitPNG(7, 5, alpha)
		saved, err := store.SaveImage(attachment.SaveImageAttachment{Data: source, MediaType: attachment.MediaPNG})
		if err != nil {
			t.Fatal(err)
		}
		stored, err := store.ReadImage(context.Background(), saved)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(stored.Data, source) {
			t.Fatal("16-bit source stored verbatim")
		}
		detected, err := DetectImage(stored.Data, DecodedImageLimits{})
		if err != nil {
			t.Fatal(err)
		}
		if detected.Depth != "uchar" || detected.Space != "srgb" || detected.HasAlpha != alpha {
			t.Fatalf("%d channels: %+v", channels, detected)
		}
	}
}

// TestSpecIndexPreparesEveryBatchMemberBeforeWrite is index.spec.ts "prepares
// every batch member before any write".
func TestSpecIndexPreparesEveryBatchMemberBeforeWrite(t *testing.T) {
	store, err := NewLocalAttachmentStore(Config{DshHome: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.SaveImages([]attachment.SaveImageAttachment{
		{Data: specFlatPNG(t, 1, 1, false), MediaType: attachment.MediaPNG},
		{Data: []byte{1, 2, 3}, MediaType: attachment.MediaPNG},
	})
	if err == nil || !strings.Contains(err.Error(), "Unsupported or malformed image data") {
		t.Fatalf("%v", err)
	}
	if _, err := os.Stat(store.Root); !os.IsNotExist(err) {
		t.Fatalf("storage root created: %v", err)
	}
}

// TestSpecIndexValidatesWithoutPersisting is index.spec.ts "validates without
// persisting: a rejected image leaves no storage root behind".
func TestSpecIndexValidatesWithoutPersisting(t *testing.T) {
	home := t.TempDir()
	store, err := NewLocalAttachmentStore(Config{DshHome: home})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ValidateImage(attachment.SaveImageAttachment{Data: []byte{1, 2, 3}, MediaType: attachment.MediaPNG}); err == nil ||
		!strings.Contains(err.Error(), "Unsupported or malformed image data") {
		t.Fatalf("%v", err)
	}
	valid := specFlatPNG(t, 1, 1, false)
	limited, err := NewLocalAttachmentStore(Config{DshHome: home, MaxImageBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := limited.ValidateImage(attachment.SaveImageAttachment{Data: valid, MediaType: attachment.MediaPNG}); attachment.CodeOf(err) != "IMAGE_TOO_LARGE" {
		t.Fatalf("code %q (%v)", attachment.CodeOf(err), err)
	}
	if err := store.ValidateImage(attachment.SaveImageAttachment{Data: valid, MediaType: attachment.MediaPNG}); err != nil {
		t.Fatalf("%v", err)
	}
	if _, err := os.Stat(store.Root); !os.IsNotExist(err) {
		t.Fatalf("storage root created: %v", err)
	}
}
