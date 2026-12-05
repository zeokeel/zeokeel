package attachment

import (
	"context"
	"encoding/json"
	"math"
	"testing"
)

type fakeStore struct {
	Unsupported
	limits ImageAttachmentLimits
	saved  [][]SaveImageAttachment
	files  []SaveFileAttachment
}

func (f *fakeStore) ImageLimits() ImageAttachmentLimits      { return f.limits }
func (f *fakeStore) ValidateImage(SaveImageAttachment) error { return nil }
func (f *fakeStore) SaveImages(inputs []SaveImageAttachment) ([]ImageAttachmentRef, error) {
	f.saved = append(f.saved, inputs)
	refs := make([]ImageAttachmentRef, len(inputs))
	for i, input := range inputs {
		refs[i] = ImageAttachmentRef{AttachmentID: AttachmentID("sha256:" + string(rune('a'+i))), MediaType: input.MediaType, Bytes: len(input.Data), Name: input.Name}
	}
	return refs, nil
}
func (f *fakeStore) SaveImage(input SaveImageAttachment) (ImageAttachmentRef, error) {
	refs, err := f.SaveImages([]SaveImageAttachment{input})
	return refs[0], err
}
func (f *fakeStore) ReadImage(context.Context, ImageAttachmentRef) (StoredImageAttachment, error) {
	return StoredImageAttachment{}, nil
}
func (f *fakeStore) SaveFile(input SaveFileAttachment) (FileAttachmentRef, error) {
	f.files = append(f.files, input)
	return FileAttachmentRef{AttachmentID: "sha256:f", Name: "blob.bin", Bytes: len(input.Data)}, nil
}

func newFake() *fakeStore {
	return &fakeStore{limits: ImageAttachmentLimits{MaxImageBytes: 100, MaxImagesPerMessage: 2, MaxMessageImageBytes: 5, MaxImagePixels: 100, MaxImageDimension: 10, MediaTypes: []ImageMediaType{MediaPNG}}}
}

func TestRequestImageDimensions(t *testing.T) {
	inf := math.Inf(1)
	cases := [][7]float64{
		{4096, 4096, 640000, inf, inf, 800, 800},
		{4096, 2048, 640000, inf, inf, 1130, 565},
		{3840, 2160, 640000, inf, inf, 1066, 600},
		{320, 240, 640000, inf, inf, 320, 240},
		{2160, 3840, 640000, inf, inf, 600, 1066},
		{1146, 3657, 4194304, 2000, 2000, 627, 2000},
		{3657, 1146, 4194304, 2000, 2000, 2000, 627},
		{4000, 800, 4194304, 3000, 300, 1500, 300},
		{800, 4000, 4194304, 300, 3000, 300, 1500},
		{4000, 4000, 1000000, 2000, 2000, 1000, 1000},
		{320, 240, 4194304, 2000, 2000, 320, 240},
		{1, 8192, 4194304, 2000, 2000, 1, 2000},
		{2, 4, 5, inf, inf, 1, 2},
	}
	for _, c := range cases {
		got := RequestImageDimensions(int(c[0]), int(c[1]), c[2], c[3], c[4])
		if got != (Dimensions{int(c[5]), int(c[6])}) {
			t.Errorf("%v: got %+v", c, got)
		}
	}
	long := [][5]int{{8000, 40, 4096, 4096, 20}, {10000, 100, 4096, 4096, 41}, {1080, 2400, 1862, 838, 1862}, {1, 9000, 4096, 1, 4096}, {320, 240, 320, 320, 240}, {320, 240, 4096, 320, 240}}
	for _, c := range long {
		if got := LongEdgeDimensions(c[0], c[1], c[2]); got != (Dimensions{c[3], c[4]}) {
			t.Errorf("%v: got %+v", c, got)
		}
	}
}

func TestAdmission(t *testing.T) {
	store := newFake()
	name := "a.png"
	refs, err := AdmitEncodedImages(store, []EncodedImageAttachment{{MediaType: MediaPNG, Data: "AAAA", Name: &name}, {MediaType: MediaPNG, Data: "AQ=="}})
	if err != nil || len(refs) != 2 || len(store.saved) != 1 || len(store.saved[0][1].Data) != 1 || store.saved[0][1].Name != nil {
		t.Fatalf("%v %v", refs, err)
	}
	for _, data := range []string{"", "AQ", "AQ=", "A===", "not base64!!", "AR=="} {
		if _, err := AdmitEncodedImages(store, []EncodedImageAttachment{{MediaType: MediaPNG, Data: data}}); CodeOf(err) != "INVALID_IMAGE_BASE64" || !IsAttachmentError(err) {
			t.Errorf("%q: %v", data, err)
		}
	}
	ref, err := AdmitEncodedFile(store, EncodedFileAttachment{Data: ""})
	if err != nil || ref.Bytes != 0 || store.files[0].Data == nil {
		t.Fatalf("empty file %v", err)
	}
	if _, err := AdmitEncodedFile(store, EncodedFileAttachment{Data: "not base64!!"}); CodeOf(err) != "INVALID_FILE_BASE64" {
		t.Fatal(err)
	}
}

func TestAdmitPromptContent(t *testing.T) {
	store := newFake()
	stored := &ImageAttachmentRef{AttachmentID: "sha256:s", MediaType: MediaPNG, Bytes: 8}
	file := &FileAttachmentRef{AttachmentID: "sha256:f", Name: "x", Bytes: 1}
	out, err := AdmitPromptContent(store, []AttachmentAdmissionPart{
		{Type: PartText, Text: "hi"},
		{Type: PartImage, Image: stored, EncodedBytes: 4},
		{Type: PartFile, File: file},
		{Type: PartImage, MediaType: MediaPNG, Data: "AQ=="},
	})
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(out)
	want := `[{"type":"text","text":"hi"},{"type":"image","attachment":{"attachmentId":"sha256:s","mediaType":"image/png","width":0,"height":0,"bytes":8}},{"type":"file","attachment":{"attachmentId":"sha256:f","name":"x","bytes":1}},{"type":"image","attachment":{"attachmentId":"sha256:a","mediaType":"image/png","width":0,"height":0,"bytes":1}}]`
	if string(encoded) != want {
		t.Fatalf("got %s", encoded)
	}
	_, err = AdmitPromptContent(store, []AttachmentAdmissionPart{
		{Type: PartImage, Image: stored, EncodedBytes: 1},
		{Type: PartImage, Image: stored, EncodedBytes: 1},
		{Type: PartImage, MediaType: MediaPNG, Data: "AQ=="},
	})
	if CodeOf(err) != "TOO_MANY_IMAGES" {
		t.Fatal(err)
	}
	if err := ValidateImageBatch(store.limits, []SaveImageAttachment{{MediaType: MediaJPEG}}); CodeOf(err) != "UNSUPPORTED_IMAGE_TYPE" {
		t.Fatal(err)
	}
}
