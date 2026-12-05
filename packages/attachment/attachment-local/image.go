// Port of DSH packages/attachment/attachment-local/src/image.ts.
//
// Raster inspection: full decode at admission, header-only probe on verified
// reads. DSH reads Sharp's metadata; this file derives the same facts from
// the container headers: format, orientation-applied dimensions, frame
// count, retained metadata (EXIF, XMP, IPTC, ICC, comments, orientation),
// sample depth, colour space and alpha.

package attachmentlocal

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"

	"golang.org/x/image/webp"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
)

// DetectedImage is decoded metadata from a supported image.
type DetectedImage struct {
	MediaType attachment.ImageMediaType
	// Width and Height are intrinsic with EXIF orientation applied.
	Width  int
	Height int
	// Animated reports more than one frame.
	Animated bool
	// CarriesMetadata reports descriptive metadata, a colour profile, or
	// orientation.
	CarriesMetadata bool
	// Depth is the Sharp sample depth (`uchar`, `ushort`).
	Depth string
	// Space is the Sharp colour space (`srgb`, `b-w`, `cmyk`, `rgb16`, `grey16`).
	Space    string
	HasAlpha bool
	// orientation is the EXIF orientation (0 when absent).
	orientation int
}

// EncodedAlphaIsCompatible checks alpha metadata for bytes produced by this
// package's encoders: libvips may omit an all-opaque alpha plane from WebP
// output, and Go's PNG encoder (the Go alpha codec) does the same; every
// other change is incompatible. sourceHasAlpha nil means the source frame is
// unspecified.
func EncodedAlphaIsCompatible(sourceHasAlpha *bool, output DetectedImage) bool {
	return sourceHasAlpha == nil || output.HasAlpha == *sourceHasAlpha ||
		(*sourceHasAlpha && !output.HasAlpha && (output.MediaType == attachment.MediaWebP || output.MediaType == attachment.MediaPNG))
}

func encodedAlphaIsCompatible(sourceHasAlpha *bool, output DetectedImage) bool {
	return EncodedAlphaIsCompatible(sourceHasAlpha, output)
}

func invalidImage(cause error) error {
	return attachment.NewAttachmentError("Unsupported or malformed image data.", "INVALID_IMAGE", cause)
}

var errTruncated = errors.New("truncated image header")

// ProbeImage parses a supported raster's header without decoding pixels.
func ProbeImage(data []byte) (DetectedImage, error) {
	detected, err := probeHeader(data)
	if err != nil {
		var attachmentErr *attachment.AttachmentError
		if errors.As(err, &attachmentErr) {
			return DetectedImage{}, err
		}
		return DetectedImage{}, invalidImage(err)
	}
	if detected.orientation >= 5 {
		detected.Width, detected.Height = detected.Height, detected.Width
	}
	return detected, nil
}

// DecodedImageLimits are admission limits applied to intrinsic dimensions;
// zero means unlimited.
type DecodedImageLimits struct {
	MaxPixels    int
	MaxDimension int
}

// DetectImage fully decodes a supported raster and returns its metadata.
func DetectImage(data []byte, limits DecodedImageLimits) (DetectedImage, error) {
	detected, err := ProbeImage(data)
	if err != nil {
		return detected, err
	}
	if limits.MaxPixels > 0 && detected.Width*detected.Height > limits.MaxPixels {
		return detected, attachment.NewAttachmentError("Image exceeds the configured decoded-pixel limit.", "IMAGE_TOO_MANY_PIXELS", nil)
	}
	if limits.MaxDimension > 0 && max(detected.Width, detected.Height) > limits.MaxDimension {
		return detected, attachment.NewAttachmentError("Image exceeds the configured per-side pixel limit.", "IMAGE_DIMENSION_TOO_LARGE", nil)
	}
	if _, err := decodeRaster(data, detected.MediaType); err != nil && !errors.Is(err, errNoDecoder) {
		return detected, invalidImage(err)
	}
	return detected, nil
}

var errNoDecoder = errors.New("no decoder for this format")

// decodeRaster decodes the first frame (GIF: every frame is decoded).
func decodeRaster(data []byte, mediaType attachment.ImageMediaType) (image.Image, error) {
	reader := bytes.NewReader(data)
	switch mediaType {
	case attachment.MediaPNG:
		return png.Decode(reader)
	case attachment.MediaJPEG:
		return jpeg.Decode(reader)
	case attachment.MediaGIF:
		all, err := gif.DecodeAll(reader)
		if err != nil {
			return nil, err
		}
		return all.Image[0], nil
	case attachment.MediaWebP:
		if frame, x, y, width, height, ok := firstWebPFrame(data); ok {
			// Animated: Sharp's default `pages: 1` is the first frame on
			// the transparent canvas.
			decoded, err := webp.Decode(bytes.NewReader(frame))
			if err != nil {
				return nil, err
			}
			canvas := image.NewNRGBA(image.Rect(0, 0, width, height))
			b := decoded.Bounds()
			draw.Draw(canvas, image.Rect(x, y, x+b.Dx(), y+b.Dy()), decoded, b.Min, draw.Src)
			return canvas, nil
		}
		return webp.Decode(reader)
	}
	return nil, errNoDecoder
}

// firstWebPFrame extracts an animated WebP's first ANMF frame as a standalone
// still WebP (its ALPH/VP8/VP8L chunks), with its canvas offset and the
// canvas size.
func firstWebPFrame(data []byte) (frame []byte, x, y, width, height int, ok bool) {
	animated := false
	for offset := 12; offset+8 <= len(data); {
		kind := string(data[offset : offset+4])
		length := int(binary.LittleEndian.Uint32(data[offset+4:]))
		body := offset + 8
		if length < 0 || body+length > len(data) {
			return nil, 0, 0, 0, 0, false
		}
		chunk := data[body : body+length]
		switch kind {
		case "VP8X":
			if length < 10 {
				return nil, 0, 0, 0, 0, false
			}
			animated = chunk[0]&0x02 != 0
			width = 1 + int(uint32(chunk[4])|uint32(chunk[5])<<8|uint32(chunk[6])<<16)
			height = 1 + int(uint32(chunk[7])|uint32(chunk[8])<<8|uint32(chunk[9])<<16)
		case "ANMF":
			if !animated || length < 16 {
				return nil, 0, 0, 0, 0, false
			}
			x = 2 * int(uint32(chunk[0])|uint32(chunk[1])<<8|uint32(chunk[2])<<16)
			y = 2 * int(uint32(chunk[3])|uint32(chunk[4])<<8|uint32(chunk[5])<<16)
			fw := 1 + int(uint32(chunk[6])|uint32(chunk[7])<<8|uint32(chunk[8])<<16)
			fh := 1 + int(uint32(chunk[9])|uint32(chunk[10])<<8|uint32(chunk[11])<<16)
			payload := chunk[16:]
			still := []byte("RIFF\x00\x00\x00\x00WEBP")
			if bytes.HasPrefix(payload, []byte("ALPH")) {
				// x/image/webp reads ALPH only behind a VP8X header.
				vp8x := make([]byte, 18)
				copy(vp8x, "VP8X")
				vp8x[4] = 10
				vp8x[8] = 0x10
				vp8x[12], vp8x[13], vp8x[14] = byte(fw-1), byte((fw-1)>>8), byte((fw-1)>>16)
				vp8x[15], vp8x[16], vp8x[17] = byte(fh-1), byte((fh-1)>>8), byte((fh-1)>>16)
				still = append(still, vp8x...)
			}
			still = append(still, payload...)
			binary.LittleEndian.PutUint32(still[4:], uint32(len(still)-8))
			return still, x, y, width, height, true
		}
		offset = body + length + length%2
	}
	return nil, 0, 0, 0, 0, false
}

func probeHeader(data []byte) (DetectedImage, error) {
	switch {
	case len(data) >= 8 && bytes.Equal(data[:8], []byte("\x89PNG\r\n\x1a\n")):
		return probePNG(data)
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return probeJPEG(data)
	case len(data) >= 6 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a"):
		return probeGIF(data)
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return probeWebP(data)
	}
	return DetectedImage{}, errors.New("unsupported image format")
}

func probePNG(data []byte) (DetectedImage, error) {
	d := DetectedImage{MediaType: attachment.MediaPNG, Depth: "uchar", Space: "srgb"}
	offset := 8
	sawHeader := false
	for offset+8 <= len(data) {
		length := int(binary.BigEndian.Uint32(data[offset:]))
		kind := string(data[offset+4 : offset+8])
		body := offset + 8
		if length < 0 || body+length+4 > len(data) {
			return d, errTruncated
		}
		chunk := data[body : body+length]
		switch kind {
		case "IHDR":
			if length < 13 {
				return d, errTruncated
			}
			d.Width = int(binary.BigEndian.Uint32(chunk[0:]))
			d.Height = int(binary.BigEndian.Uint32(chunk[4:]))
			bitDepth, colorType := chunk[8], chunk[9]
			gray := colorType == 0 || colorType == 4
			if bitDepth == 16 {
				d.Depth = "ushort"
				if gray {
					d.Space = "grey16"
				} else {
					d.Space = "rgb16"
				}
			} else if gray {
				d.Space = "b-w"
			}
			d.HasAlpha = colorType == 4 || colorType == 6
			sawHeader = true
		case "tRNS":
			d.HasAlpha = true
		case "iCCP", "eXIf", "tEXt", "zTXt", "iTXt":
			d.CarriesMetadata = true
			if kind == "eXIf" {
				d.orientation = exifOrientation(chunk)
			}
		case "acTL":
			if length >= 4 && binary.BigEndian.Uint32(chunk) > 1 {
				// libvips' PNG loader reads APNG as its default image (one page).
			}
		case "IEND":
			if !sawHeader {
				return d, errTruncated
			}
			return d, nil
		}
		offset = body + length + 4
	}
	if !sawHeader {
		return d, errTruncated
	}
	return d, nil
}

func probeJPEG(data []byte) (DetectedImage, error) {
	d := DetectedImage{MediaType: attachment.MediaJPEG, Depth: "uchar", Space: "srgb"}
	offset := 2
	for offset+4 <= len(data) {
		if data[offset] != 0xFF {
			return d, errors.New("malformed JPEG marker")
		}
		marker := data[offset+1]
		if marker == 0xFF {
			offset++
			continue
		}
		if marker == 0xD8 || (marker >= 0xD0 && marker <= 0xD7) || marker == 0x01 {
			offset += 2
			continue
		}
		length := int(binary.BigEndian.Uint16(data[offset+2:]))
		body := offset + 4
		if length < 2 || offset+2+length > len(data) {
			return d, errTruncated
		}
		segment := data[body : offset+2+length]
		switch {
		case marker == 0xE1 && bytes.HasPrefix(segment, []byte("Exif\x00\x00")):
			d.CarriesMetadata = true
			d.orientation = exifOrientation(segment[6:])
		case marker == 0xE1 && bytes.HasPrefix(segment, []byte("http://ns.adobe.com/xap/1.0/\x00")):
			d.CarriesMetadata = true
		case marker == 0xE2 && bytes.HasPrefix(segment, []byte("ICC_PROFILE\x00")):
			d.CarriesMetadata = true
		case marker == 0xED && bytes.HasPrefix(segment, []byte("Photoshop 3.0\x00")):
			d.CarriesMetadata = true
		case marker == 0xFE:
			d.CarriesMetadata = true
		case (marker >= 0xC0 && marker <= 0xCF) && marker != 0xC4 && marker != 0xC8 && marker != 0xCC:
			if len(segment) < 6 {
				return d, errTruncated
			}
			d.Height = int(binary.BigEndian.Uint16(segment[1:]))
			d.Width = int(binary.BigEndian.Uint16(segment[3:]))
			switch segment[5] {
			case 1:
				d.Space = "b-w"
			case 4:
				d.Space = "cmyk"
			}
			if segment[0] > 8 {
				d.Depth = "ushort"
			}
			return d, nil
		case marker == 0xDA:
			return d, errors.New("JPEG scan before frame header")
		}
		offset += 2 + length
	}
	return d, errTruncated
}

func probeGIF(data []byte) (DetectedImage, error) {
	// Gifload always decodes to RGBA, so Sharp reports alpha for every GIF,
	// transparent or not; a re-encoded GIF therefore takes the WebP ladder
	// (DSH tests/normalization.spec.ts "always re-encodes GIF as a single
	// still frame" pins `detected.hasAlpha === true`).
	d := DetectedImage{MediaType: attachment.MediaGIF, Depth: "uchar", Space: "srgb", HasAlpha: true}
	if len(data) < 13 {
		return d, errTruncated
	}
	d.Width = int(binary.LittleEndian.Uint16(data[6:]))
	d.Height = int(binary.LittleEndian.Uint16(data[8:]))
	offset := 13
	if data[10]&0x80 != 0 {
		offset += 3 << (int(data[10]&0x07) + 1)
	}
	frames := 0
	for offset < len(data) {
		switch data[offset] {
		case 0x3B:
			d.Animated = frames > 1
			return d, nil
		case 0x21:
			if offset+2 > len(data) {
				return d, errTruncated
			}
			label := data[offset+1]
			offset += 2
			for offset < len(data) {
				size := int(data[offset])
				offset++
				if size == 0 {
					break
				}
				if offset+size > len(data) {
					return d, errTruncated
				}
				offset += size
			}
			if label == 0xFE {
				d.CarriesMetadata = true
			}
		case 0x2C:
			frames++
			if offset+10 > len(data) {
				return d, errTruncated
			}
			flags := data[offset+9]
			offset += 10
			if flags&0x80 != 0 {
				offset += 3 << (int(flags&0x07) + 1)
			}
			offset++ // LZW minimum code size
			for offset < len(data) {
				size := int(data[offset])
				offset++
				if size == 0 {
					break
				}
				offset += size
			}
		default:
			return d, errors.New("malformed GIF block")
		}
	}
	if frames == 0 {
		return d, errTruncated
	}
	d.Animated = frames > 1
	return d, nil
}

func probeWebP(data []byte) (DetectedImage, error) {
	d := DetectedImage{MediaType: attachment.MediaWebP, Depth: "uchar", Space: "srgb"}
	offset := 12
	frames := 0
	sized := false
	for offset+8 <= len(data) {
		kind := string(data[offset : offset+4])
		length := int(binary.LittleEndian.Uint32(data[offset+4:]))
		body := offset + 8
		if length < 0 || body+length > len(data) {
			return d, errTruncated
		}
		chunk := data[body : body+length]
		switch kind {
		case "VP8X":
			if length < 10 {
				return d, errTruncated
			}
			flags := chunk[0]
			d.HasAlpha = flags&0x10 != 0
			if flags&(0x20|0x08|0x04) != 0 {
				d.CarriesMetadata = true
			}
			d.Width = 1 + int(uint32(chunk[4])|uint32(chunk[5])<<8|uint32(chunk[6])<<16)
			d.Height = 1 + int(uint32(chunk[7])|uint32(chunk[8])<<8|uint32(chunk[9])<<16)
			sized = true
		case "VP8 ":
			if length < 10 || chunk[3] != 0x9d || chunk[4] != 0x01 || chunk[5] != 0x2a {
				return d, errors.New("malformed VP8 frame")
			}
			if !sized {
				d.Width = int(binary.LittleEndian.Uint16(chunk[6:]) & 0x3fff)
				d.Height = int(binary.LittleEndian.Uint16(chunk[8:]) & 0x3fff)
				sized = true
			}
			frames = max(frames, 1)
		case "VP8L":
			if length < 5 || chunk[0] != 0x2f {
				return d, errors.New("malformed VP8L frame")
			}
			bits := binary.LittleEndian.Uint32(chunk[1:])
			if !sized {
				d.Width = int(bits&0x3fff) + 1
				d.Height = int(bits>>14&0x3fff) + 1
				d.HasAlpha = bits>>28&1 != 0
				sized = true
			}
			frames = max(frames, 1)
		case "ANMF":
			frames++
		case "EXIF":
			d.orientation = exifOrientation(chunk)
		}
		offset = body + length + length%2
	}
	if !sized || frames == 0 {
		return d, errTruncated
	}
	d.Animated = frames > 1
	return d, nil
}

// exifOrientation reads tag 0x0112 from a TIFF-structured EXIF block.
func exifOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 0
	}
	var order binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 0
	}
	ifd := int(order.Uint32(tiff[4:]))
	if ifd+2 > len(tiff) {
		return 0
	}
	count := int(order.Uint16(tiff[ifd:]))
	for i := 0; i < count; i++ {
		entry := ifd + 2 + i*12
		if entry+12 > len(tiff) {
			return 0
		}
		if order.Uint16(tiff[entry:]) == 0x0112 {
			value := int(order.Uint16(tiff[entry+8:]))
			if value >= 1 && value <= 8 {
				return value
			}
			return 0
		}
	}
	return 0
}
