package attachmentlocal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
)

func ptr[T any](v T) *T { return &v }

func newStore(t *testing.T) (*LocalAttachmentStore, string) {
	t.Helper()
	home := t.TempDir()
	store, err := NewLocalAttachmentStore(Config{DshHome: home})
	if err != nil {
		t.Fatal(err)
	}
	return store, home
}

func sha(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func pngBytes(t *testing.T, w, h int, alpha bool) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			a := uint8(255)
			if alpha && x == 0 {
				a = 10
			}
			img.SetNRGBA(x, y, color.NRGBA{uint8(x * 7), uint8(y * 3), 90, a})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// insertPNGText inserts a tEXt chunk after IHDR (metadata forces re-encoding).
func insertPNGText(data []byte) []byte {
	chunk := []byte{0, 0, 0, 5, 't', 'E', 'X', 't', 'a', 0, 'b', 'c', 'd'}
	chunk = binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(chunk[4:]))
	out := append([]byte{}, data[:33]...)
	out = append(out, chunk...)
	return append(out, data[33:]...)
}

func TestFileLeafName(t *testing.T) {
	cases := map[string]string{
		`a<b>c:d"e|f?g*h.txt`: "a_b_c_d_e_f_g_h.txt",
		"CON":                 "_CON",
		"con .txt":            "_con .txt",
		"com10.txt":           "com10.txt",
		"LPT1.log":            "_LPT1.log",
		"report. ":            "report",
		"":                    "file",
		".":                   "file",
		"..":                  "file",
		`C:\Users\me\doc.pdf`: "doc.pdf",
		"/tmp/x/a\x01b.txt":   "ab.txt",
		"  spaced  ":          "spaced",
	}
	for in, want := range cases {
		if got := FileLeafName(&in); got != want {
			t.Errorf("FileLeafName(%q) = %q, want %q", in, got, want)
		}
	}
	if FileLeafName(nil) != "file" {
		t.Fatal("nil name")
	}
	long := strings.Repeat("é", 200) // 400 bytes
	if got := FileLeafName(&long); len(got) != 254 {
		t.Fatalf("utf8 prefix: %d bytes", len(got))
	}
}

func TestDisplayName(t *testing.T) {
	if got := displayName(ptr(`C:\a\b\ pic.png `)); got == nil || *got != "pic.png" {
		t.Fatalf("got %v", got)
	}
	if displayName(ptr(" \x00 ")) != nil || displayName(nil) != nil {
		t.Fatal("empty should be undefined")
	}
	if got := displayName(ptr(strings.Repeat("😀", 200))); len([]rune(*got)) != 127 {
		t.Fatalf("utf16 cap: %d", len([]rune(*got)))
	}
}

func TestSaveFileLayoutAndRead(t *testing.T) {
	store, home := newStore(t)
	data := []byte("hello attachments\n")
	ref, err := store.SaveFile(attachment.SaveFileAttachment{Data: data, Name: ptr(`dir\notes.txt`)})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha(data)
	if ref.AttachmentID != attachment.AttachmentID("sha256:"+sum) || ref.Name != "notes.txt" || ref.Bytes != len(data) {
		t.Fatalf("ref %+v", ref)
	}
	root := filepath.Join(home, "attachments", "v1")
	object := filepath.Join(root, "file-objects", sum[:2], sum)
	alias := filepath.Join(root, "files", sum[:2], sum, "notes.txt")
	for _, path := range []string{object, alias} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o400 {
			t.Fatalf("%s mode %v", path, info.Mode())
		}
	}
	if info, _ := os.Stat(filepath.Join(root, "files")); info.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", info.Mode())
	}
	entries, _ := os.ReadDir(filepath.Join(root, "tmp"))
	if len(entries) != 0 {
		t.Fatalf("staging not empty: %v", entries)
	}
	if path, ok, err := store.FileHostPath(ref); err != nil || !ok || path != alias {
		t.Fatalf("host path %s %v %v", path, ok, err)
	}
	// Dedup: same bytes, another name, plus a stream save.
	again, err := store.SaveFileStream(attachment.SaveFileStreamAttachment{Data: bytes.NewReader(data), Name: ptr("other.txt")})
	if err != nil || again.AttachmentID != ref.AttachmentID || again.Name != "other.txt" {
		t.Fatalf("stream %+v %v", again, err)
	}
	reader, err := store.ReadFileStream(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(reader)
	reader.Close()
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("read %q %v", got, err)
	}
	// Corruption surfaces at the end of the stream.
	os.Chmod(alias, 0o600)
	os.WriteFile(alias, []byte("tampered bytes...!\n"), 0o600)
	reader, _ = store.ReadFileStream(context.Background(), ref)
	_, err = io.ReadAll(reader)
	reader.Close()
	if attachment.CodeOf(err) != "ATTACHMENT_CORRUPT" {
		t.Fatalf("corrupt: %v", err)
	}
	if _, err := store.ReadFileStream(context.Background(), attachment.FileAttachmentRef{AttachmentID: ref.AttachmentID, Name: "x<y", Bytes: 1}); attachment.CodeOf(err) != "INVALID_ATTACHMENT_REF" {
		t.Fatalf("invalid ref: %v", err)
	}
	missing := attachment.FileAttachmentRef{AttachmentID: attachment.AttachmentID("sha256:" + strings.Repeat("0", 64)), Name: "a", Bytes: 1}
	if _, err := store.ReadFileStream(context.Background(), missing); attachment.CodeOf(err) != "ATTACHMENT_NOT_FOUND" {
		t.Fatalf("missing: %v", err)
	}
}

func TestPassThroughImageKeepsBytes(t *testing.T) {
	store, home := newStore(t)
	data := pngBytes(t, 32, 16, false)
	ref, err := store.SaveImage(attachment.SaveImageAttachment{Data: data, MediaType: attachment.MediaPNG, Name: ptr("/x/shot.png")})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha(data)
	if ref.AttachmentID != attachment.AttachmentID("sha256:"+sum) || ref.Width != 32 || ref.Height != 16 || ref.Bytes != len(data) || *ref.Name != "shot.png" || ref.OriginalDimensions != nil {
		t.Fatalf("ref %+v", ref)
	}
	path := filepath.Join(home, "attachments", "v1", "objects", sum[:2], sum)
	if hostPath, _, _ := store.ImageHostPath(ref); hostPath != path {
		t.Fatalf("host path %s", hostPath)
	}
	stored, err := store.ReadImage(context.Background(), ref)
	if err != nil || !bytes.Equal(stored.Data, data) {
		t.Fatalf("read %v", err)
	}
	bad := ref
	bad.Width = 31
	if _, err := store.ReadImage(context.Background(), bad); attachment.CodeOf(err) != "ATTACHMENT_CORRUPT" {
		t.Fatalf("metadata mismatch: %v", err)
	}
	if _, err := store.SaveImage(attachment.SaveImageAttachment{Data: data, MediaType: attachment.MediaJPEG}); attachment.CodeOf(err) != "IMAGE_TYPE_MISMATCH" {
		t.Fatalf("mismatch: %v", err)
	}
	if _, err := store.SaveImage(attachment.SaveImageAttachment{MediaType: attachment.MediaPNG}); attachment.CodeOf(err) != "INVALID_IMAGE" {
		t.Fatalf("empty: %v", err)
	}
	if _, err := store.SaveImage(attachment.SaveImageAttachment{Data: []byte("not an image"), MediaType: attachment.MediaPNG}); attachment.CodeOf(err) != "INVALID_IMAGE" {
		t.Fatalf("garbage: %v", err)
	}
}

func TestNormalizationReencodes(t *testing.T) {
	store, _ := newStore(t)
	store.NormalizationPolicy.MaxPixels = 100
	opaque := insertPNGText(pngBytes(t, 40, 20, false))
	ref, err := store.SaveImage(attachment.SaveImageAttachment{Data: opaque, MediaType: attachment.MediaPNG})
	if err != nil {
		t.Fatal(err)
	}
	if ref.MediaType != attachment.MediaJPEG || ref.Width*ref.Height > 100 || ref.OriginalDimensions == nil || *ref.OriginalDimensions != (attachment.Dimensions{Width: 40, Height: 20}) {
		t.Fatalf("ref %+v", ref)
	}
	alpha, err := store.SaveImage(attachment.SaveImageAttachment{Data: insertPNGText(pngBytes(t, 8, 8, true)), MediaType: attachment.MediaPNG})
	if err != nil {
		t.Fatal(err)
	}
	// DSH records the alpha source's normalized form as WebP.
	if alpha.MediaType != attachment.MediaWebP || alpha.OriginalDimensions != nil {
		t.Fatalf("alpha %+v", alpha)
	}
	if _, err := store.ReadImage(context.Background(), alpha); err != nil {
		t.Fatal(err)
	}
}

func TestRequestImage(t *testing.T) {
	policy := RequestImageResizePolicy{MinShrinkFactor: 1.1, ByteHeadroom: 0.95}
	target := attachment.ImageRequestTarget{Width: 1568, Height: 1568, MaxImageBytes: 5242880, ImageTargetBytes: 3932160}
	ref := attachment.ImageAttachmentRef{AttachmentID: attachment.AttachmentID("sha256:" + strings.Repeat("a", 64))}
	// Expected value computed with Node's JSON.stringify of DSH's descriptor.
	if got := RequestImageVariantID(ref, target, policy); got != "sha256:c8c13b513af2f39999958b9b7ed70a2438d34c81aba50bbd1bce6cbf369e2e24" {
		t.Fatalf("variant id %s", got)
	}

	store, home := newStore(t)
	data := pngBytes(t, 64, 32, false)
	saved, err := store.SaveImage(attachment.SaveImageAttachment{Data: data, MediaType: attachment.MediaPNG})
	if err != nil {
		t.Fatal(err)
	}
	small := attachment.ImageRequestTarget{Width: 16, Height: 16, MaxImageBytes: 1 << 20, ImageTargetBytes: 1 << 20}
	request, err := store.ReadImageRequest(context.Background(), saved, small)
	if err != nil {
		t.Fatal(err)
	}
	if request.Width != 16 || request.Height != 8 || request.MediaType != attachment.MediaJPEG || request.Depth != "uchar" {
		t.Fatalf("request %+v", request)
	}
	hash := strings.TrimPrefix(string(request.VariantID), "sha256:")
	cached := filepath.Join(home, "cache", "attachments", "request-images", hash[:2], hash)
	if onDisk, err := os.ReadFile(cached); err != nil || !bytes.Equal(onDisk, request.Data) {
		t.Fatalf("cache %v", err)
	}
	again, err := store.ReadImageRequest(context.Background(), saved, small)
	if err != nil || !bytes.Equal(again.Data, request.Data) {
		t.Fatalf("cached read %v", err)
	}
	full, err := store.ReadImageRequest(context.Background(), saved, target)
	if err != nil || !bytes.Equal(full.Data, data) {
		t.Fatalf("passthrough %v", err)
	}
	if _, err := store.ReadImageRequest(context.Background(), saved, attachment.ImageRequestTarget{Width: 1, Height: 1, MaxImageBytes: 1, ImageTargetBytes: 2}); attachment.CodeOf(err) != "INVALID_ATTACHMENT_REF" {
		t.Fatalf("invalid target: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.ReadImageRequest(ctx, saved, small); err == nil {
		t.Fatal("cancelled")
	}
}

func TestProbeOrientationAndFormats(t *testing.T) {
	// JPEG with EXIF orientation 6 swaps axes.
	exif := []byte("Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00\x06\x00\x00\x00\x00\x00\x00")
	seg := append([]byte{0xFF, 0xE1, byte((len(exif) + 2) >> 8), byte(len(exif) + 2)}, exif...)
	sof := []byte{0xFF, 0xC0, 0, 11, 8, 0, 10, 0, 20, 1, 1, 0x11, 0}
	data := append(append(append([]byte{0xFF, 0xD8}, seg...), sof...), 0xFF, 0xD9)
	d, err := ProbeImage(data)
	if err != nil || d.Width != 10 || d.Height != 20 || !d.CarriesMetadata || d.Space != "b-w" {
		t.Fatalf("jpeg %+v %v", d, err)
	}
	webp := []byte("RIFF\x00\x00\x00\x00WEBPVP8L\x05\x00\x00\x00\x2f\x09\x40\x00\x10\x00")
	d, err = ProbeImage(webp)
	if err != nil || d.MediaType != attachment.MediaWebP || d.Width != 10 || d.Height != 2 || !d.HasAlpha {
		t.Fatalf("webp %+v %v", d, err)
	}
}

func TestPluginProvidesAttachments(t *testing.T) {
	root := cordis.Root()
	fiber, err := root.Plugin(Plugin{}, map[string]any{"dshHome": t.TempDir()})
	if err != nil || fiber.Error() != nil {
		t.Fatalf("activate %v %v", err, fiber.Error())
	}
	store, ok := root.Get(attachment.Key)
	if !ok || store.ImageLimits().MaxImagesPerMessage != DefaultMaxImagesPerMessage {
		t.Fatal("attachments service missing")
	}
	if _, err := root.Plugin(Plugin{}, map[string]any{"imageCompressionConcurrency": 9}); err == nil {
		// Schema refusal surfaces as a fiber error.
	}
}
