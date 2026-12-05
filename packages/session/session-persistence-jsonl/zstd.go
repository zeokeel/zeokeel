// Port of DSH packages/session/session-persistence-jsonl/src/zstd.ts,
// zstd-private-decoder.ts and zstd-public-decoder.ts.
//
// Checksummed Zstandard frames via github.com/klauspost/compress/zstd. Each
// write is one complete frame (Node zstdCompress with ZSTD_c_checksumFlag);
// the frame scanner walks frame/block headers without decoding so a torn
// final frame is detected and its byte offset reported. DSH's two decoder
// strategies (private Node binding / public zlib) collapse into one
// klauspost decoder.

package sessionpersistencejsonl

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sync"

	"github.com/klauspost/compress/zstd"
)

const zstdMagic = 0xFD2FB528

// ZstdFrameRange is one complete frame's byte range [Start, End).
type ZstdFrameRange struct{ Start, End int }

// ZstdFrameScan lists complete frames; TornStart is -1 without a torn tail.
type ZstdFrameScan struct {
	Frames    []ZstdFrameRange
	TornStart int
}

// ScanZstdFrames walks frame boundaries. maxFrames <= 0 means unlimited.
func ScanZstdFrames(buffer []byte, maxFrames int) (ZstdFrameScan, error) {
	scan := ZstdFrameScan{TornStart: -1}
	torn := func(start int) (ZstdFrameScan, error) {
		scan.TornStart = start
		return scan, nil
	}
	offset := 0
	for offset < len(buffer) {
		start := offset
		if len(buffer)-offset < 4 {
			return torn(start)
		}
		if binary.LittleEndian.Uint32(buffer[offset:]) != zstdMagic {
			return scan, fmt.Errorf("corrupt Zstandard session log: invalid frame magic at byte %d", offset)
		}
		offset += 4
		if offset == len(buffer) {
			return torn(start)
		}
		descriptor := buffer[offset]
		offset++
		if descriptor&0x18 != 0 {
			return scan, fmt.Errorf("corrupt Zstandard session log: reserved frame-header bit at byte %d", offset-1)
		}
		contentSizeFlag := descriptor >> 6
		singleSegment := descriptor&0x20 != 0
		checksum := descriptor&0x04 != 0
		dictionaryFlag := int(descriptor & 0x03)
		dictionaryBytes := dictionaryFlag
		if dictionaryFlag == 3 {
			dictionaryBytes = 4
		}
		contentSizeBytes := 0
		if contentSizeFlag == 0 {
			if singleSegment {
				contentSizeBytes = 1
			}
		} else {
			contentSizeBytes = 1 << contentSizeFlag
		}
		remainingHeaderBytes := dictionaryBytes + contentSizeBytes
		if !singleSegment {
			remainingHeaderBytes++
		}
		if len(buffer)-offset < remainingHeaderBytes {
			return torn(start)
		}
		offset += remainingHeaderBytes
		for {
			if len(buffer)-offset < 3 {
				return torn(start)
			}
			blockHeader := uint32(buffer[offset]) | uint32(buffer[offset+1])<<8 | uint32(buffer[offset+2])<<16
			offset += 3
			lastBlock := blockHeader&1 != 0
			blockType := (blockHeader >> 1) & 0x03
			blockSize := int(blockHeader >> 3)
			if blockType == 0x03 {
				return scan, fmt.Errorf("corrupt Zstandard session log: reserved block type at byte %d", offset-3)
			}
			payloadBytes := blockSize
			if blockType == 0x01 {
				payloadBytes = 1
			}
			if len(buffer)-offset < payloadBytes {
				return torn(start)
			}
			offset += payloadBytes
			if lastBlock {
				break
			}
		}
		if checksum {
			if len(buffer)-offset < 4 {
				return torn(start)
			}
			offset += 4
		}
		scan.Frames = append(scan.Frames, ZstdFrameRange{Start: start, End: offset})
		if maxFrames > 0 && len(scan.Frames) == maxFrames {
			return scan, nil
		}
	}
	return scan, nil
}

var (
	encoderOnce sync.Once
	encoder     *zstd.Encoder
	decoderOnce sync.Once
	decoder     *zstd.Decoder
)

func sharedEncoder() *zstd.Encoder {
	encoderOnce.Do(func() {
		// Level 3 is libzstd's default (Node zstdCompress); CRC is the
		// ZSTD_c_checksumFlag frame checksum.
		encoder, _ = zstd.NewWriter(nil,
			zstd.WithEncoderLevel(zstd.SpeedDefault),
			zstd.WithEncoderCRC(true),
			zstd.WithZeroFrames(true),
			zstd.WithEncoderConcurrency(1))
	})
	return encoder
}

func sharedDecoder() *zstd.Decoder {
	decoderOnce.Do(func() {
		decoder, _ = zstd.NewReader(nil, zstd.WithDecoderConcurrency(0), zstd.WithDecoderMaxWindow(1<<31))
	})
	return decoder
}

// CompressZstdFrame compresses input into exactly one checksummed frame.
func CompressZstdFrame(input []byte) []byte {
	return sharedEncoder().EncodeAll(input, make([]byte, 0, len(input)/2+32))
}

// DecompressZstdFrame decodes complete frames.
func DecompressZstdFrame(input []byte) ([]byte, error) {
	return sharedDecoder().DecodeAll(input, nil)
}

// DecodeZstdFrames decodes each listed complete frame in order (the DSH
// ZstdFrameDecoder generator), calling yield with each plaintext.
func DecodeZstdFrames(source []byte, frames []ZstdFrameRange, yield func([]byte) error) error {
	for _, frame := range frames {
		plaintext, err := DecompressZstdFrame(source[frame.Start:frame.End])
		if err != nil {
			return err
		}
		if err := yield(plaintext); err != nil {
			return err
		}
	}
	return nil
}

// DecompressZstdPrefix decodes as much plaintext as an incomplete frame
// yields: every complete block, as Node's zstdDecompress with
// finishFlush ZSTD_e_flush does on a truncated input. klauspost/compress
// emits nothing for an unterminated frame, so the complete blocks are
// re-framed (no content size, no checksum, last-block bit on the final
// complete block) and decoded as one frame.
func DecompressZstdPrefix(input []byte) ([]byte, error) {
	if len(input) < 5 || binary.LittleEndian.Uint32(input) != zstdMagic {
		return nil, errors.New("zstd: truncated or invalid frame header")
	}
	descriptor := input[4]
	offset := 5
	contentSizeFlag := descriptor >> 6
	singleSegment := descriptor&0x20 != 0
	dictionaryFlag := int(descriptor & 0x03)
	dictionaryBytes := dictionaryFlag
	if dictionaryFlag == 3 {
		dictionaryBytes = 4
	}
	contentSizeBytes := 0
	if contentSizeFlag == 0 {
		if singleSegment {
			contentSizeBytes = 1
		}
	} else {
		contentSizeBytes = 1 << contentSizeFlag
	}
	var windowDescriptor byte
	if !singleSegment {
		if len(input) < offset+1 {
			return nil, errors.New("zstd: truncated frame header")
		}
		windowDescriptor = input[offset]
		offset++
	}
	if len(input) < offset+dictionaryBytes+contentSizeBytes {
		return nil, errors.New("zstd: truncated frame header")
	}
	dictionary := input[offset : offset+dictionaryBytes]
	offset += dictionaryBytes
	if singleSegment {
		var contentSize uint64
		for i := contentSizeBytes - 1; i >= 0; i-- {
			contentSize = contentSize<<8 | uint64(input[offset+i])
		}
		if contentSizeBytes == 2 {
			contentSize += 256
		}
		exponent := 0
		for (uint64(1) << (10 + exponent)) < contentSize {
			exponent++
		}
		windowDescriptor = byte(exponent << 3)
	}
	offset += contentSizeBytes
	frame := []byte{0x28, 0xB5, 0x2F, 0xFD, byte(dictionaryFlag), windowDescriptor}
	frame = append(frame, dictionary...)
	lastHeader := -1
	for len(input)-offset >= 3 {
		blockHeader := uint32(input[offset]) | uint32(input[offset+1])<<8 | uint32(input[offset+2])<<16
		blockType := (blockHeader >> 1) & 0x03
		payload := int(blockHeader >> 3)
		if blockType == 0x01 {
			payload = 1
		}
		if blockType == 0x03 || len(input)-offset-3 < payload {
			break
		}
		lastHeader = len(frame)
		frame = append(frame, input[offset:offset+3+payload]...)
		offset += 3 + payload
		if blockHeader&1 != 0 {
			break
		}
	}
	if lastHeader < 0 {
		return []byte{}, nil
	}
	frame[lastHeader] |= 1
	return DecompressZstdFrame(frame)
}
