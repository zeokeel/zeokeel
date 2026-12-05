// Port of DSH packages/attachment/attachment/src/admission.ts.
//
// Wire-form admission of base64-encoded uploads.

package attachment

import "encoding/base64"

// decodeCanonicalBase64 decodes one upload payload while rejecting
// non-canonical base64 forms (DSH: Buffer decode, then re-encode equality).
func decodeCanonicalBase64(data string, acceptEmpty bool, code string) ([]byte, error) {
	decoded, err := base64.StdEncoding.DecodeString(data)
	if (data == "" && !acceptEmpty) || err != nil || base64.StdEncoding.EncodeToString(decoded) != data {
		message := "File upload is not canonical base64."
		if code == "INVALID_IMAGE_BASE64" {
			message = "Image upload is not canonical base64."
		}
		return nil, NewAttachmentError(message, code, nil)
	}
	if decoded == nil {
		decoded = []byte{}
	}
	return decoded, nil
}

// AdmitEncodedImages admits one wire image batch: enforce canonical base64 on
// every member, then delegate batch admission to store.SaveImages. It returns
// durable references in the same order as images.
func AdmitEncodedImages(store AttachmentStore, images []EncodedImageAttachment) ([]ImageAttachmentRef, error) {
	inputs := make([]SaveImageAttachment, len(images))
	for i, image := range images {
		data, err := decodeCanonicalBase64(image.Data, false, "INVALID_IMAGE_BASE64")
		if err != nil {
			return nil, err
		}
		inputs[i] = SaveImageAttachment{Data: data, MediaType: image.MediaType, Name: image.Name}
	}
	return store.SaveImages(inputs)
}

// AdmitEncodedFile admits one wire file upload: enforce canonical base64 (an
// empty file is a valid zero-byte payload), then delegate verbatim commit to
// store.SaveFile.
func AdmitEncodedFile(store AttachmentStore, file EncodedFileAttachment) (FileAttachmentRef, error) {
	data, err := decodeCanonicalBase64(file.Data, true, "INVALID_FILE_BASE64")
	if err != nil {
		return FileAttachmentRef{}, err
	}
	return store.SaveFile(SaveFileAttachment{Data: data, Name: file.Name})
}
