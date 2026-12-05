// Port of DSH packages/attachment/attachment-local/tests/request-image.spec.ts.
//
// The request-image cache needs Sharp only for its inputs, which the Sharp-free
// fixture set supplies. Two DSH cases replace module/instance methods with
// `vi.spyOn`; Go cannot intercept a function value, so this port adds the two
// documented seams the ported code exposes for exactly those injection points
// (`encodeRequestCandidate`, `readImageForRequest`) and documents each
// substitution on the case.

package attachmentlocal

import (
	"bytes"
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
)

// specRequestStore returns a store and its harness home.
func specRequestStore(t *testing.T) (*LocalAttachmentStore, string) {
	t.Helper()
	home := t.TempDir()
	store, err := NewLocalAttachmentStore(Config{DshHome: home})
	if err != nil {
		t.Fatal(err)
	}
	return store, home
}

// specCachePath mirrors DSH's `<home>/cache/attachments/request-images/<aa>/<hash>`.
func specCachePath(home string, variant attachment.ImageVariantID) string {
	hash := strings.TrimPrefix(string(variant), "sha256:")
	return filepath.Join(home, "cache", "attachments", "request-images", hash[:2], hash)
}

// specSavePNG saves one image through the service.
func specSavePNG(t *testing.T, store *LocalAttachmentStore, data []byte, name *string) attachment.ImageAttachmentRef {
	t.Helper()
	ref, err := store.SaveImage(attachment.SaveImageAttachment{Data: data, MediaType: attachment.MediaPNG, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

// TestSpecRequestImageRebuildsClearedCache is request-image.spec.ts "rebuilds a
// cleared cache without moving or losing durable attachments".
func TestSpecRequestImageRebuildsClearedCache(t *testing.T) {
	fallbackHome := t.TempDir()
	t.Setenv("DSH_HOME", fallbackHome)
	store, home := specRequestStore(t)
	ref := specSavePNG(t, store, specFlatPNG(t, 64, 32, false), nil)
	stored, err := store.ReadImage(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	fileData := []byte{0, 1, 2, 255}
	fileRef, err := store.SaveFile(attachment.SaveFileAttachment{Data: fileData, Name: ptr("notes.bin")})
	if err != nil {
		t.Fatal(err)
	}
	target := attachment.ImageRequestTarget{Width: 22, Height: 11, MaxImageBytes: 4096, ImageTargetBytes: 4096}
	initial, err := store.ReadImageRequest(context.Background(), ref, target)
	if err != nil {
		t.Fatal(err)
	}
	if store.Root != filepath.Join(home, "attachments", "v1") {
		t.Fatalf("root %s", store.Root)
	}
	path := specCachePath(home, initial.VariantID)
	if on, err := os.ReadFile(path); err != nil || !bytes.Equal(on, initial.Data) {
		t.Fatalf("cache %v", err)
	}
	hash := strings.TrimPrefix(string(initial.VariantID), "sha256:")
	if _, err := os.Stat(filepath.Join(store.Root, "request-images", hash[:2], hash)); !os.IsNotExist(err) {
		t.Fatalf("request image nested under the durable root: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(home, "cache")); err != nil {
		t.Fatal(err)
	}

	reopened, err := NewLocalAttachmentStore(Config{DshHome: home})
	if err != nil {
		t.Fatal(err)
	}
	again, err := reopened.ReadImage(context.Background(), ref)
	if err != nil || !bytes.Equal(again.Data, stored.Data) {
		t.Fatalf("reopened read %v", err)
	}
	filePath, _, err := reopened.FileHostPath(fileRef)
	if err != nil {
		t.Fatal(err)
	}
	if on, err := os.ReadFile(filePath); err != nil || !bytes.Equal(on, fileData) {
		t.Fatalf("file %v", err)
	}
	regenerated, err := reopened.ReadImageRequest(context.Background(), ref, target)
	if err != nil || regenerated.VariantID != initial.VariantID || !bytes.Equal(regenerated.Data, initial.Data) {
		t.Fatalf("regenerated %v", err)
	}
	if on, err := os.ReadFile(path); err != nil || !bytes.Equal(on, initial.Data) {
		t.Fatalf("cache rebuilt %v", err)
	}
	if entries, err := os.ReadDir(fallbackHome); err != nil || len(entries) != 0 {
		t.Fatalf("fallback home %v %v", entries, err)
	}
}

// TestSpecRequestImagePassThroughAndBatch is request-image.spec.ts "passes
// through an in-budget attachment and composes ordered request reads".
func TestSpecRequestImagePassThroughAndBatch(t *testing.T) {
	store, _ := specRequestStore(t)
	first := specSavePNG(t, store, specFlatPNG(t, 8, 4, false), nil)
	second := specSavePNG(t, store, specFlatPNG(t, 4, 8, false), nil)
	stored, err := store.ReadImage(context.Background(), first)
	if err != nil {
		t.Fatal(err)
	}
	target := attachment.ImageRequestTarget{Width: 8, Height: 8, MaxImageBytes: 1 << 20, ImageTargetBytes: 1 << 20}
	request, err := store.ReadImageRequest(context.Background(), first, target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(request.Data, stored.Data) {
		t.Fatal("in-budget attachment was re-encoded")
	}
	reversed, err := store.ReadImageRequest(context.Background(), second, target)
	if err != nil {
		t.Fatal(err)
	}
	if request.Attachment.AttachmentID != first.AttachmentID || reversed.Attachment.AttachmentID != second.AttachmentID {
		t.Fatalf("%s %s", request.Attachment.AttachmentID, reversed.Attachment.AttachmentID)
	}
}

// TestSpecRequestImageRejectsInvalidTargets is request-image.spec.ts "rejects
// invalid request targets". Go's target fields are integers, so the 1.5 height
// of the DSH case becomes a zero height, the same rejection path.
func TestSpecRequestImageRejectsInvalidTargets(t *testing.T) {
	store, _ := specRequestStore(t)
	ref := specSavePNG(t, store, specFlatPNG(t, 8, 4, false), nil)
	cases := []struct {
		target  attachment.ImageRequestTarget
		message string
	}{
		{attachment.ImageRequestTarget{Width: 0, Height: 4, MaxImageBytes: 100, ImageTargetBytes: 100}, "Image request width must be a positive integer"},
		{attachment.ImageRequestTarget{Width: 8, Height: 0, MaxImageBytes: 100, ImageTargetBytes: 100}, "Image request height must be a positive integer"},
		{attachment.ImageRequestTarget{Width: 8, Height: 4, MaxImageBytes: 0, ImageTargetBytes: 0}, "Image request maxImageBytes must be a positive integer"},
		{attachment.ImageRequestTarget{Width: 8, Height: 4, MaxImageBytes: 100, ImageTargetBytes: 101}, "Image request imageTargetBytes must not exceed maxImageBytes."},
	}
	for _, test := range cases {
		_, err := store.ReadImageRequest(context.Background(), ref, test.target)
		if err == nil || !strings.Contains(err.Error(), test.message) {
			t.Fatalf("%+v: %v", test.target, err)
		}
	}
}

// TestSpecRequestImageLongEdgeTargets is request-image.spec.ts "resizes by the
// long edge to the exact target and keys the cache by target".
func TestSpecRequestImageLongEdgeTargets(t *testing.T) {
	store, _ := specRequestStore(t)
	const maxBytes = 2 * 1024 * 1024
	square := specSavePNG(t, store, specFlatPNG(t, 2048, 2048, false), nil)
	small := specSavePNG(t, store, specFlatPNG(t, 800, 800, false), nil)
	thin := specSavePNG(t, store, specFlatPNG(t, 8000, 40, false), nil)
	wide := specSavePNG(t, store, specFlatPNG(t, 1920, 1080, false), nil)
	tall := specSavePNG(t, store, specFlatPNG(t, 1080, 1920, false), nil)

	request := func(ref attachment.ImageAttachmentRef, width, height int) attachment.RequestImageAttachment {
		t.Helper()
		value, err := store.ReadImageRequest(context.Background(), ref, attachment.ImageRequestTarget{
			Width: width, Height: height, MaxImageBytes: maxBytes, ImageTargetBytes: maxBytes,
		})
		if err != nil {
			t.Fatalf("%dx%d: %v", width, height, err)
		}
		return value
	}

	squareRequest := request(square, 1302, 1302)
	smallRequest := request(small, 800, 800)
	thinRequest := request(thin, 4096, 20)
	wideRequest := request(wide, 1708, 961)
	tallRequest := request(tall, 961, 1708)
	smaller := request(square, 1024, 1024)
	enlarged := request(thin, 9000, 45)

	if squareRequest.Width != 1302 || squareRequest.Height != 1302 || squareRequest.MediaType != attachment.MediaJPEG {
		t.Fatalf("%+v", squareRequest)
	}
	if smallRequest.Width != 800 || smallRequest.Height != 800 || smallRequest.MediaType != attachment.MediaPNG {
		t.Fatalf("%+v", smallRequest)
	}
	storedSmall, err := store.ReadImage(context.Background(), small)
	if err != nil || !bytes.Equal(smallRequest.Data, storedSmall.Data) {
		t.Fatalf("small passthrough %v", err)
	}
	if thinRequest.Width != 4096 || thinRequest.Height != 20 {
		t.Fatalf("thin %+v", thinRequest)
	}
	if wideRequest.Width != 1708 || wideRequest.Height != 961 {
		t.Fatalf("wide %+v", wideRequest)
	}
	if tallRequest.Width != 961 || tallRequest.Height != 1708 {
		t.Fatalf("tall %+v", tallRequest)
	}
	if enlarged.Width != 8000 || enlarged.Height != 40 {
		t.Fatalf("enlarged %+v", enlarged)
	}
	if smaller.VariantID == squareRequest.VariantID || enlarged.VariantID == thinRequest.VariantID {
		t.Fatal("variant ids collide across targets")
	}
}

// TestSpecRequestImageRoundedShortEdge is request-image.spec.ts "encodes the
// rounded short edge at the route target".
func TestSpecRequestImageRoundedShortEdge(t *testing.T) {
	store, _ := specRequestStore(t)
	ref := specSavePNG(t, store, specFlatPNG(t, 1224, 1429, false), nil)
	request, err := store.ReadImageRequest(context.Background(), ref, attachment.ImageRequestTarget{
		Width: 1187, Height: 1386, MaxImageBytes: 2 * 1024 * 1024, ImageTargetBytes: 2 * 1024 * 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	if request.Width != 1187 || request.Height != 1386 {
		t.Fatalf("%+v", request)
	}
	detected, err := ProbeImage(request.Data)
	if err != nil || detected.Width != 1187 || detected.Height != 1386 {
		t.Fatalf("%+v %v", detected, err)
	}
}

// TestSpecRequestImageKeepsDimensionsWhenSoftTargetUnreachable is
// request-image.spec.ts "keeps dimensions when only the soft target is
// unreachable".
func TestSpecRequestImageKeepsDimensionsWhenSoftTargetUnreachable(t *testing.T) {
	store, _ := specRequestStore(t)
	ref := specSavePNG(t, store, specFlatPNG(t, 1, 1, false), nil)
	request, err := store.ReadImageRequest(context.Background(), ref, attachment.ImageRequestTarget{
		Width: 1, Height: 1, MaxImageBytes: 1024, ImageTargetBytes: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if request.MediaType != attachment.MediaJPEG {
		t.Fatalf("%+v", request)
	}
	if request.Bytes <= 1 {
		t.Fatalf("%d bytes", request.Bytes)
	}
	if request.Width != 1 || request.Height != 1 {
		t.Fatalf("%+v", request)
	}
}

// TestSpecRequestImageShrinksUntilItFits is request-image.spec.ts "shrinks an
// oversized request until the encoded bytes fit, alpha=%s".
func TestSpecRequestImageShrinksUntilItFits(t *testing.T) {
	for _, alpha := range []bool{false, true} {
		store, _ := specRequestStore(t)
		source := specComplexAlphaPNG(t, 256, 128, false)
		if !alpha {
			// DSH's `removeAlpha()`: the same noise without the alpha band.
			source = specRGBPNG(t, 256, 128, specNoiseRGB(256, 128, 0x2545f491))
		}
		ref := specSavePNG(t, store, source, nil)
		stored, err := store.ReadImage(context.Background(), ref)
		if err != nil {
			t.Fatal(err)
		}
		target := attachment.ImageRequestTarget{Width: 256, Height: 128, MaxImageBytes: 2048, ImageTargetBytes: 2048}
		request, err := store.ReadImageRequest(context.Background(), ref, target)
		if err != nil {
			t.Fatalf("alpha=%v: %v", alpha, err)
		}
		if request.Bytes > target.MaxImageBytes {
			t.Fatalf("alpha=%v: %d bytes", alpha, request.Bytes)
		}
		if request.Width >= 256 || request.Height >= 128 {
			t.Fatalf("alpha=%v: %dx%d", alpha, request.Width, request.Height)
		}
		detected, err := ProbeImage(request.Data)
		if err != nil || detected.Width != request.Width || detected.Height != request.Height {
			t.Fatalf("alpha=%v: %+v %v", alpha, detected, err)
		}
		after, err := store.ReadImage(context.Background(), ref)
		if err != nil || !bytes.Equal(after.Data, stored.Data) {
			t.Fatalf("alpha=%v: source changed", alpha)
		}
		again, err := store.ReadImageRequest(context.Background(), ref, target)
		if err != nil || again.VariantID != request.VariantID || !bytes.Equal(again.Data, request.Data) {
			t.Fatalf("alpha=%v: cache miss %v", alpha, err)
		}
	}
}

// TestSpecRequestImageRespectsDimensionBounds is request-image.spec.ts
// "respects both dimension bounds before enforcing the byte limit".
func TestSpecRequestImageRespectsDimensionBounds(t *testing.T) {
	store, _ := specRequestStore(t)
	ref := specSavePNG(t, store, specFlatPNG(t, 64, 32, false), nil)
	request, err := store.ReadImageRequest(context.Background(), ref, attachment.ImageRequestTarget{
		Width: 64, Height: 4, MaxImageBytes: 4096, ImageTargetBytes: 4096,
	})
	if err != nil {
		t.Fatal(err)
	}
	if request.Width != 8 || request.Height != 4 {
		t.Fatalf("%dx%d", request.Width, request.Height)
	}
}

// TestSpecRequestImageMinimumShrinkStep is request-image.spec.ts "makes the
// configured minimum shrink step when the encoded image barely exceeds its hard
// cap".
func TestSpecRequestImageMinimumShrinkStep(t *testing.T) {
	store, _ := specRequestStore(t)
	ref := specSavePNG(t, store, specComplexAlphaPNG(t, 128, 128, false), nil)
	baseline, err := store.ReadImageRequest(context.Background(), ref, attachment.ImageRequestTarget{
		Width: 128, Height: 128, MaxImageBytes: 100_000, ImageTargetBytes: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := store.ReadImageRequest(context.Background(), ref, attachment.ImageRequestTarget{
		Width: 128, Height: 128, MaxImageBytes: baseline.Bytes - 1, ImageTargetBytes: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if limit := int(math.Floor(128 / 1.1)); result.Width > limit {
		t.Fatalf("%d wide, limit %d", result.Width, limit)
	}
	if result.Bytes >= baseline.Bytes {
		t.Fatalf("%d bytes, baseline %d", result.Bytes, baseline.Bytes)
	}
}

// TestSpecRequestImageAbortsOutstandingEncoding is request-image.spec.ts "stops
// byte-limit resizing when the caller aborts an outstanding encoding". DSH
// replaces the module-level encoder with vi.spyOn; Go uses the
// encodeRequestCandidate seam.
func TestSpecRequestImageAbortsOutstandingEncoding(t *testing.T) {
	store, home := specRequestStore(t)
	ref := specSavePNG(t, store, specComplexAlphaPNG(t, 128, 128, false), nil)
	stored, err := store.ReadImage(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	var calls int32
	var once sync.Once
	original := encodeRequestCandidate
	encodeRequestCandidate = func(attempts []func() (EncodedImage, error), target int) (EncodedImage, bool, error) {
		atomic.AddInt32(&calls, 1)
		once.Do(func() { close(entered) })
		<-release
		return original(attempts, target)
	}
	defer func() { encodeRequestCandidate = original }()

	ctx, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("cancel between request-image encodings")
	result := make(chan error, 1)
	go func() {
		_, err := ReadRequestImageFile(ctx, filepath.Join(home, "cache", "attachments"), stored,
			attachment.ImageRequestTarget{Width: 128, Height: 128, MaxImageBytes: 1024, ImageTargetBytes: 1024},
			RequestImageResizePolicy{MinShrinkFactor: 1.1, ByteHeadroom: 0.95})
		result <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("encoding did not start")
	}
	cancel(reason)
	close(release)
	select {
	case err := <-result:
		if !errors.Is(err, reason) {
			t.Fatalf("err %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("request did not stop")
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("%d encodings", got)
	}
}

// TestSpecRequestImageImpossibleHardLimit is request-image.spec.ts "rejects an
// impossible hard limit after reaching one pixel".
func TestSpecRequestImageImpossibleHardLimit(t *testing.T) {
	store, _ := specRequestStore(t)
	ref := specSavePNG(t, store, specFlatPNG(t, 64, 32, false), nil)
	_, err := store.ReadImageRequest(context.Background(), ref, attachment.ImageRequestTarget{
		Width: 64, Height: 32, MaxImageBytes: 1, ImageTargetBytes: 1,
	})
	if attachment.CodeOf(err) != "IMAGE_REQUEST_TOO_LARGE" {
		t.Fatalf("code %q (%v)", attachment.CodeOf(err), err)
	}
	if !strings.Contains(err.Error(), "1x1 pixels") {
		t.Fatalf("message %q", err.Error())
	}
}

// TestSpecRequestImageInvalidSoftTargets is request-image.spec.ts "rejects
// invalid soft targets and a soft target above the hard limit".
func TestSpecRequestImageInvalidSoftTargets(t *testing.T) {
	store, _ := specRequestStore(t)
	ref := specSavePNG(t, store, specFlatPNG(t, 8, 4, false), nil)
	for _, soft := range []int{0, -1, 101} {
		_, err := store.ReadImageRequest(context.Background(), ref, attachment.ImageRequestTarget{
			Width: 8, Height: 4, MaxImageBytes: 100, ImageTargetBytes: soft,
		})
		if attachment.CodeOf(err) != "INVALID_ATTACHMENT_REF" {
			t.Fatalf("soft %d: code %q (%v)", soft, attachment.CodeOf(err), err)
		}
	}
}

// TestSpecRequestImageRebuildsOversizedCacheEntry is request-image.spec.ts
// "rebuilds a cached image whose dimensions fit but whose actual bytes exceed
// the hard limit".
func TestSpecRequestImageRebuildsOversizedCacheEntry(t *testing.T) {
	store, home := specRequestStore(t)
	ref := specSavePNG(t, store, specFlatPNG(t, 64, 32, false), nil)
	target := attachment.ImageRequestTarget{Width: 22, Height: 11, MaxImageBytes: 4096, ImageTargetBytes: 4096}
	initial, err := store.ReadImageRequest(context.Background(), ref, target)
	if err != nil {
		t.Fatal(err)
	}
	path := specCachePath(home, initial.VariantID)
	oversized := append(append([]byte{}, initial.Data...), make([]byte, target.MaxImageBytes)...)
	detected, err := ProbeImage(oversized)
	if err != nil || detected.Width != 22 || detected.Height != 11 {
		t.Fatalf("%+v %v", detected, err)
	}
	if err := os.WriteFile(path, oversized, 0o600); err != nil {
		t.Fatal(err)
	}
	rebuilt, err := store.ReadImageRequest(context.Background(), ref, target)
	if err != nil {
		t.Fatal(err)
	}
	if rebuilt.Bytes > target.MaxImageBytes || !bytes.Equal(rebuilt.Data, initial.Data) {
		t.Fatalf("%d bytes", rebuilt.Bytes)
	}
}

// TestSpecRequestImageCacheIdentity is request-image.spec.ts "includes both byte
// limits and resize controls in the cache identity".
func TestSpecRequestImageCacheIdentity(t *testing.T) {
	store, home := specRequestStore(t)
	ref := specSavePNG(t, store, specFlatPNG(t, 64, 32, false), nil)
	target := attachment.ImageRequestTarget{Width: 22, Height: 11, MaxImageBytes: 4096, ImageTargetBytes: 1024}
	original, err := store.ReadImageRequest(context.Background(), ref, target)
	if err != nil {
		t.Fatal(err)
	}
	softer := target
	softer.ImageTargetBytes = 2048
	softerRequest, err := store.ReadImageRequest(context.Background(), ref, softer)
	if err != nil {
		t.Fatal(err)
	}
	larger := target
	larger.MaxImageBytes = 8192
	largerRequest, err := store.ReadImageRequest(context.Background(), ref, larger)
	if err != nil {
		t.Fatal(err)
	}
	configured, err := NewLocalAttachmentStore(Config{DshHome: home, RequestImageMinShrinkFactor: 1.5, RequestImageByteHeadroom: 0.9})
	if err != nil {
		t.Fatal(err)
	}
	resized, err := configured.ReadImageRequest(context.Background(), ref, target)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[attachment.ImageVariantID]bool{}
	for _, id := range []attachment.ImageVariantID{original.VariantID, softerRequest.VariantID, largerRequest.VariantID, resized.VariantID} {
		ids[id] = true
	}
	if len(ids) != 4 {
		t.Fatalf("%d distinct ids", len(ids))
	}
}

// TestSpecRequestImageRegeneratesInvalidCache is request-image.spec.ts
// "regenerates invalid, oversized, incompatible, or mismatched cached
// variants".
func TestSpecRequestImageRegeneratesInvalidCache(t *testing.T) {
	store, home := specRequestStore(t)
	ref := specSavePNG(t, store, specFlatPNG(t, 64, 32, false), nil)
	target := attachment.ImageRequestTarget{Width: 22, Height: 11, MaxImageBytes: 4096, ImageTargetBytes: 4096}
	initial, err := store.ReadImageRequest(context.Background(), ref, target)
	if err != nil {
		t.Fatal(err)
	}
	path := specCachePath(home, initial.VariantID)

	noisy := specNoisePNG(t, 64, 64, 0x2545f491)
	// The fixtures must be rejected for the reason the case names, so their
	// detector facts are asserted first.
	for _, probe := range []struct {
		name  string
		data  []byte
		check func(DetectedImage) bool
	}{
		{"oversized", noisy, func(d DetectedImage) bool { return len(noisy) > target.MaxImageBytes }},
		{"depth16", spec16BitPNG(16, 8, false), func(d DetectedImage) bool { return d.Depth == "ushort" }},
		{"cmyk", specCMYKJPEG(), func(d DetectedImage) bool { return d.Space == "cmyk" }},
		{"tooWide", specFlatPNG(t, 23, 11, false), func(d DetectedImage) bool { return d.Width > target.Width }},
		{"unexpectedAlpha", specComplexAlphaPNG(t, 16, 8, false), func(d DetectedImage) bool { return d.HasAlpha }},
	} {
		detected, err := ProbeImage(probe.data)
		if err != nil || !probe.check(detected) {
			t.Fatalf("%s fixture %+v %v", probe.name, detected, err)
		}
	}
	invalid := []struct {
		name string
		data []byte
	}{
		{"oversized", noisy},
		{"depth16", spec16BitPNG(16, 8, false)},
		{"cmyk", specCMYKJPEG()},
		{"tooWide", specFlatPNG(t, 23, 11, false)},
		{"unexpectedAlpha", specComplexAlphaPNG(t, 16, 8, false)},
		{"garbage", []byte{1, 2, 3}},
	}
	for _, test := range invalid {
		if err := os.WriteFile(path, test.data, 0o600); err != nil {
			t.Fatal(err)
		}
		regenerated, err := store.ReadImageRequest(context.Background(), ref, target)
		if err != nil {
			t.Fatalf("%s: %v", test.name, err)
		}
		if !bytes.Equal(regenerated.Data, initial.Data) {
			t.Fatalf("%s: cache not regenerated", test.name)
		}
	}
}

// TestSpecRequestImageStablePreviews is request-image.spec.ts "derives stable
// square and wide previews and separates route budgets in the cache key".
func TestSpecRequestImageStablePreviews(t *testing.T) {
	store, _ := specRequestStore(t)
	square := specSavePNG(t, store, specFlatPNG(t, 2048, 2048, false), ptr("square.png"))
	wide := specSavePNG(t, store, specFlatPNG(t, 2048, 1024, false), ptr("wide.png"))

	request := func(ref attachment.ImageAttachmentRef, width, height int) attachment.RequestImageAttachment {
		t.Helper()
		value, err := store.ReadImageRequest(context.Background(), ref, attachment.ImageRequestTarget{
			Width: width, Height: height, MaxImageBytes: 1 << 20, ImageTargetBytes: 1 << 20,
		})
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	squareRequest := request(square, 800, 800)
	wideRequest := request(wide, 1130, 565)
	repeated := request(wide, 1130, 565)
	low := request(wide, 724, 362)

	if squareRequest.Width != 800 || squareRequest.Height != 800 {
		t.Fatalf("%+v", squareRequest)
	}
	if wideRequest.Width != 1130 || wideRequest.Height != 565 {
		t.Fatalf("%+v", wideRequest)
	}
	if repeated.VariantID != wideRequest.VariantID || !bytes.Equal(repeated.Data, wideRequest.Data) {
		t.Fatal("repeated request is not stable")
	}
	if low.VariantID == wideRequest.VariantID {
		t.Fatal("route budgets share a cache key")
	}
	if low.Width*low.Height > 512*512+low.Width {
		t.Fatalf("%dx%d exceeds the low budget", low.Width, low.Height)
	}
}

// TestSpecRequestImageRoutesByAlpha is request-image.spec.ts "routes opaque
// pixels to JPEG and preserves alpha on the WebP ladder".
func TestSpecRequestImageRoutesByAlpha(t *testing.T) {
	store, _ := specRequestStore(t)
	const side = 256
	photoPixels := make([]uint8, side*side*4)
	alphaPixels := make([]uint8, side*side*4)
	random := newSpecRand(0x2545f491)
	for pixel := 0; pixel < side*side; pixel++ {
		state := uint32(random.next())
		photoPixels[pixel*4] = uint8(state)
		photoPixels[pixel*4+1] = uint8(state >> 8)
		photoPixels[pixel*4+2] = uint8(state >> 16)
		photoPixels[pixel*4+3] = 0xff
		copy(alphaPixels[pixel*4:pixel*4+3], photoPixels[pixel*4:pixel*4+3])
		alphaPixels[pixel*4+3] = uint8(pixel)
	}
	photo := specSavePNG(t, store, specRGBAPNG(t, side, side, photoPixels), nil)
	alpha := specSavePNG(t, store, specRGBAPNG(t, side, side, alphaPixels), nil)

	photoRequest, err := store.ReadImageRequest(context.Background(), photo, attachment.ImageRequestTarget{
		Width: 128, Height: 128, MaxImageBytes: 1 << 20, ImageTargetBytes: 1 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	alphaRequest, err := store.ReadImageRequest(context.Background(), alpha, attachment.ImageRequestTarget{
		Width: 128, Height: 128, MaxImageBytes: 64 * 1024, ImageTargetBytes: 4_096,
	})
	if err != nil {
		t.Fatal(err)
	}
	if photoRequest.MediaType != attachment.MediaJPEG {
		t.Fatalf("opaque %+v", photoRequest)
	}
	if alphaRequest.MediaType != attachment.MediaWebP {
		t.Fatalf("alpha %+v", alphaRequest)
	}
	// DSH asserts `bytes > 4096`: libwebp cannot bring 128x128 noisy alpha
	// under the soft target, so the case proves the soft target is only a
	// preference. The Go VP8 encoder compresses this content below it, so the
	// port asserts the identity-independent contract twice: the output stays
	// under the hard cap at the route dimensions, and an unreachable soft
	// target still yields the smallest ladder output without shrinking.
	if alphaRequest.Bytes > 64*1024 {
		t.Fatalf("alpha %d bytes", alphaRequest.Bytes)
	}
	unreachable, err := store.ReadImageRequest(context.Background(), alpha, attachment.ImageRequestTarget{
		Width: 128, Height: 128, MaxImageBytes: 64 * 1024, ImageTargetBytes: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if unreachable.Bytes <= 1 || unreachable.Width != 128 || unreachable.Height != 128 {
		t.Fatalf("unreachable soft target %+v", unreachable)
	}
	if alphaRequest.Width != 128 || alphaRequest.Height != 128 {
		t.Fatalf("%+v", alphaRequest)
	}
	detected, err := ProbeImage(alphaRequest.Data)
	if err != nil || !detected.HasAlpha || detected.Depth != "uchar" || detected.Space != "srgb" {
		t.Fatalf("%+v %v", detected, err)
	}
}

// TestSpecRequestImageProjects16BitPNG is request-image.spec.ts "projects a
// 16-bit %s-channel PNG as a bounded 8-bit request image".
func TestSpecRequestImageProjects16BitPNG(t *testing.T) {
	for _, channels := range []int{3, 4} {
		alpha := channels == 4
		store, _ := specRequestStore(t)
		ref := specSavePNG(t, store, spec16BitPNG(64, 32, alpha), nil)
		request, err := store.ReadImageRequest(context.Background(), ref, attachment.ImageRequestTarget{
			Width: 22, Height: 11, MaxImageBytes: 1 << 20, ImageTargetBytes: 1 << 20,
		})
		if err != nil {
			t.Fatalf("%d channels: %v", channels, err)
		}
		if request.Bytes > 1<<20 || request.Width*request.Height > 16*16 {
			t.Fatalf("%d channels: %dx%d %d bytes", channels, request.Width, request.Height, request.Bytes)
		}
		detected, err := ProbeImage(request.Data)
		if err != nil || detected.Depth != "uchar" || detected.Space != "srgb" || detected.HasAlpha != alpha {
			t.Fatalf("%d channels: %+v %v", channels, detected, err)
		}
	}
}

// TestSpecRequestImageAcceptsOmittedOpaqueAlpha is request-image.spec.ts
// "accepts a resized WebP request version that omits an all-opaque alpha plane".
func TestSpecRequestImageAcceptsOmittedOpaqueAlpha(t *testing.T) {
	store, _ := specRequestStore(t)
	ref := specSavePNG(t, store, specComplexAlphaPNG(t, 64, 32, true), nil)
	request, err := store.ReadImageRequest(context.Background(), ref, attachment.ImageRequestTarget{
		Width: 22, Height: 11, MaxImageBytes: 1 << 20, ImageTargetBytes: 1 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if request.MediaType != attachment.MediaWebP {
		t.Fatalf("%+v", request)
	}
	detected, err := ProbeImage(request.Data)
	if err != nil || detected.HasAlpha {
		t.Fatalf("%+v %v", detected, err)
	}
}

// TestSpecRequestImageKeepsComplexBackedBelowOneMiB is request-image.spec.ts
// "keeps a complex 640,000-pixel request version below 1 MiB".
func TestSpecRequestImageKeepsComplexBackedBelowOneMiB(t *testing.T) {
	store, _ := specRequestStore(t)
	source := specRGBPNG(t, 1024, 1024, specNoiseRGB(1024, 1024, 0x6d2b79f5))
	ref := specSavePNG(t, store, source, nil)
	request, err := store.ReadImageRequest(context.Background(), ref, attachment.ImageRequestTarget{
		Width: 800, Height: 800, MaxImageBytes: 1 << 20, ImageTargetBytes: 1 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if request.Width != 800 || request.Height != 800 {
		t.Fatalf("%dx%d", request.Width, request.Height)
	}
	if request.Bytes > 1<<20 {
		t.Fatalf("%d bytes", request.Bytes)
	}
}

// TestSpecRequestImageSharesOneTransform is request-image.spec.ts "shares one
// request transform between concurrent callers without sharing cancellation".
// DSH counts CompressionLimiter.run calls with vi.spyOn; the Go port counts
// transform starts through the readImageForRequest seam, which is the same
// injection point.
func TestSpecRequestImageSharesOneTransform(t *testing.T) {
	store, _ := specRequestStore(t)
	ref := specSavePNG(t, store, specFlatPNG(t, 2048, 1024, false), ptr("shared.png"))
	policy := attachment.ImageRequestTarget{Width: 1130, Height: 565, MaxImageBytes: 1 << 20, ImageTargetBytes: 1 << 20}

	entered := make(chan struct{})
	release := make(chan struct{})
	var calls int32
	original := readImageForRequest
	readImageForRequest = func(s *LocalAttachmentStore, ctx context.Context, ref attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
		if atomic.AddInt32(&calls, 1) == 1 {
			close(entered)
			<-release
		}
		return original(s, ctx, ref)
	}
	defer func() { readImageForRequest = original }()

	ctx, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("cancel one waiter")
	cancelled := make(chan error, 1)
	go func() {
		_, err := store.ReadImageRequest(ctx, ref, policy)
		cancelled <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("transform did not start")
	}
	completed := make(chan attachment.RequestImageAttachment, 1)
	failure := make(chan error, 1)
	go func() {
		value, err := store.ReadImageRequest(context.Background(), ref, policy)
		if err != nil {
			failure <- err
			return
		}
		completed <- value
	}()
	// DSH's `readImageRequest` registers its waiter synchronously before it
	// returns the promise; the Go call registers inside a goroutine, so wait
	// for both waiters to join the shared transform first.
	key := string(RequestImageVariantID(ref, policy, store.resizePolicy))
	waitFor(t, func() bool {
		store.mu.Lock()
		defer store.mu.Unlock()
		op := store.inflight[key]
		return op != nil && op.waiters == 2
	})
	cancel(reason)
	close(release)

	select {
	case err := <-cancelled:
		if !errors.Is(err, reason) {
			t.Fatalf("cancelled waiter: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled waiter did not return")
	}
	select {
	case value := <-completed:
		if value.Width != 1130 || value.Height != 565 {
			t.Fatalf("%+v", value)
		}
	case err := <-failure:
		t.Fatalf("completed waiter: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("completed waiter did not return")
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("%d transforms", got)
	}
}

// TestSpecRequestImageAbortsUnderlyingTransform is request-image.spec.ts
// "aborts the underlying request transform after its only waiter cancels". DSH
// reads the signal its readImage mock received; the Go seam hands the test the
// shared context, whose cause is the caller's reason.
func TestSpecRequestImageAbortsUnderlyingTransform(t *testing.T) {
	store, _ := specRequestStore(t)
	ref := specSavePNG(t, store, specFlatPNG(t, 2048, 1024, false), ptr("cancelled.png"))
	policy := attachment.ImageRequestTarget{Width: 1130, Height: 565, MaxImageBytes: 1 << 20, ImageTargetBytes: 1 << 20}

	entered := make(chan struct{})
	shared := make(chan context.Context, 1)
	var calls int32
	original := readImageForRequest
	readImageForRequest = func(_ *LocalAttachmentStore, ctx context.Context, _ attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
		atomic.AddInt32(&calls, 1)
		shared <- ctx
		close(entered)
		<-ctx.Done()
		return attachment.StoredImageAttachment{}, context.Cause(ctx)
	}
	defer func() { readImageForRequest = original }()

	ctx, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("cancel only transform waiter")
	result := make(chan error, 1)
	go func() {
		_, err := store.ReadImageRequest(ctx, ref, policy)
		result <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("transform did not start")
	}
	transformCtx := <-shared
	cancel(reason)

	select {
	case err := <-result:
		if !errors.Is(err, reason) {
			t.Fatalf("waiter: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waiter did not return")
	}
	waitFor(t, func() bool { return context.Cause(transformCtx) == reason })
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("%d transforms", got)
	}
}

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(time.Millisecond)
	}
}

// TestSpecRequestImageReplacesAbortedTransform is request-image.spec.ts
// "normalizes a non-Error cancellation and replaces an aborted shared
// transform". Go cancellations always carry an error cause, so the non-Error
// normalization has no analogue; the replacement half is asserted here.
func TestSpecRequestImageReplacesAbortedTransform(t *testing.T) {
	store, _ := specRequestStore(t)
	ref := specSavePNG(t, store, specFlatPNG(t, 2048, 1024, false), ptr("replace.png"))
	policy := attachment.ImageRequestTarget{Width: 1130, Height: 565, MaxImageBytes: 1 << 20, ImageTargetBytes: 1 << 20}

	entered := make(chan struct{})
	var calls int32
	original := readImageForRequest
	readImageForRequest = func(s *LocalAttachmentStore, ctx context.Context, ref attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
		if atomic.AddInt32(&calls, 1) == 1 {
			close(entered)
			<-ctx.Done()
			return attachment.StoredImageAttachment{}, context.Cause(ctx)
		}
		return original(s, ctx, ref)
	}
	defer func() { readImageForRequest = original }()

	ctx, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("cancelled")
	result := make(chan error, 1)
	go func() {
		_, err := store.ReadImageRequest(ctx, ref, policy)
		result <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("transform did not start")
	}
	cancel(reason)
	select {
	case err := <-result:
		if !errors.Is(err, reason) {
			t.Fatalf("waiter: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waiter did not return")
	}
	replacement, err := store.ReadImageRequest(context.Background(), ref, policy)
	if err != nil {
		t.Fatalf("replacement: %v", err)
	}
	if replacement.Width != 1130 || replacement.Height != 565 {
		t.Fatalf("%+v", replacement)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("%d transforms", got)
	}
}
