// Go-only: a lossless WebP (VP8L) encoder for the alpha path of encoding.go.
//
// DSH encodes a source that carries alpha as *lossy* WebP through Sharp
// (libvips + libwebp), one candidate per ladder quality. Neither the Go
// standard library nor golang.org/x/image has a WebP encoder, and a VP8
// (lossy) encoder is out of scope, so this file writes the other WebP
// bitstream: VP8L lossless, which needs no DCT quantiser and reproduces the
// source pixels exactly. The output is a genuine WebP file (`image/webp`,
// VP8L chunk), so every consumer that sniffs the container — including DSH
// reading a shared home — accepts it, and the attachment keeps the media type
// DSH records for alpha sources.
//
// The transforms used are the subtract-green transform plus a distance-1 RLE
// match pass (flat areas, the dominant content of alpha sources such as
// screenshots, collapse to a handful of tokens), with canonical Huffman codes
// per channel. There is no predictor transform and no general LZ77 search, so
// output is larger than libwebp's, and because it is lossless the quality
// ladder cannot trade size for fidelity: alpha sources get one candidate
// (see PARITY.md).
//
// Bitstream layout follows the VP8L specification as implemented by the
// decoder in golang.org/x/image/vp8l, which the round-trip tests use.

package attachmentlocal

import (
	"encoding/binary"
	"errors"
	"image"
)

// VP8L transform types (spec section 3).
const (
	vp8lTransformPredictor     = 0
	vp8lTransformSubtractGreen = 2
)

// vp8lPredictorTileBits is the log-2 predictor tile size: 16x16 pixel tiles
// keep the mode image tiny while still letting a flat band choose its own
// predictor.
const vp8lPredictorTileBits = 4

// VP8L alphabet sizes (spec section 5.2.2).
const (
	vp8lNumLiteralCodes  = 256
	vp8lNumLengthCodes   = 24
	vp8lNumDistanceCodes = 40
	vp8lGreenAlphabet    = vp8lNumLiteralCodes + vp8lNumLengthCodes
	vp8lMaxCodeLength    = 15
	vp8lMaxRLELength     = 4096
)

// vp8lBitWriter packs bits least-significant-first, as VP8L requires.
type vp8lBitWriter struct {
	buf  []byte
	bits uint64
	n    uint
}

func (w *vp8lBitWriter) writeBits(value uint32, count uint) {
	if count == 0 {
		return
	}
	w.bits |= uint64(value&(1<<count-1)) << w.n
	w.n += count
	for w.n >= 8 {
		w.buf = append(w.buf, byte(w.bits))
		w.bits >>= 8
		w.n -= 8
	}
}

// writeCode writes a canonical Huffman code most-significant-bit first: the
// first bit read from the stream is the top bit of the canonical code.
func (w *vp8lBitWriter) writeCode(code uint32, length uint) {
	for i := int(length) - 1; i >= 0; i-- {
		w.writeBits(code>>uint(i)&1, 1)
	}
}

// finish appends the partial byte.
func (w *vp8lBitWriter) finish() []byte {
	if w.n > 0 {
		w.buf = append(w.buf, byte(w.bits))
		w.bits, w.n = 0, 0
	}
	return w.buf
}

// vp8lHuffman is one channel's code: either the "simple" one/two-symbol form
// (only for the five channel trees) or canonical code lengths.
type vp8lHuffman struct {
	lengths []uint8
	codes   []uint32
	simple  []int
}

// emit writes one symbol of this code.
func (h *vp8lHuffman) emit(w *vp8lBitWriter, symbol int) {
	switch len(h.simple) {
	case 1: // a one-symbol code emits no bits
		return
	case 2:
		if symbol == h.simple[0] {
			w.writeBits(0, 1)
		} else {
			w.writeBits(1, 1)
		}
		return
	}
	w.writeCode(h.codes[symbol], uint(h.lengths[symbol]))
}

// vp8lCodeLengthCodeOrder is the transmission order of the code-length code's
// code lengths (spec section 5.2.2).
var vp8lCodeLengthCodeOrder = [19]uint8{17, 18, 0, 1, 2, 3, 4, 5, 16, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}

// vp8lSimpleHuffman returns the one/two-symbol form when it applies.
func vp8lSimpleHuffman(used []int) (vp8lHuffman, bool) {
	switch len(used) {
	case 0:
		return vp8lHuffman{simple: []int{0}}, true
	case 1:
		if used[0] < 256 {
			return vp8lHuffman{simple: []int{used[0]}}, true
		}
	case 2:
		if used[0] < 256 && used[1] < 256 {
			return vp8lHuffman{simple: used}, true
		}
	}
	return vp8lHuffman{}, false
}

// vp8lFullHuffman builds canonical code lengths over freq, limited to maxBits;
// a tree that would need more bits falls back to a complete fixed-length code.
func vp8lFullHuffman(freq []int, maxBits int) vp8lHuffman {
	used := make([]int, 0, len(freq))
	for symbol, count := range freq {
		if count > 0 {
			used = append(used, symbol)
		}
	}
	lengths := huffmanLengths(freq, used)
	maxLength := 0
	for _, length := range lengths {
		maxLength = max(maxLength, int(length))
	}
	if maxLength > maxBits {
		lengths = fixedLengths(used, maxBits)
	}
	return vp8lHuffman{lengths: lengths, codes: canonicalCodes(lengths, maxBits)}
}

// vp8lChannelHuffman builds a channel's code, preferring the simple form.
func vp8lChannelHuffman(freq []int) vp8lHuffman {
	used := make([]int, 0, len(freq))
	for symbol, count := range freq {
		if count > 0 {
			used = append(used, symbol)
		}
	}
	if simple, ok := vp8lSimpleHuffman(used); ok {
		return simple
	}
	return vp8lFullHuffman(freq, vp8lMaxCodeLength)
}

// huffmanLengths assigns Huffman code lengths for the symbols in used.
func huffmanLengths(freq []int, used []int) []uint8 {
	if len(used) == 0 {
		return []uint8{}
	}
	const none = -1
	type node struct {
		left, right int
		symbol      int
	}
	nodes := make([]node, 0, 2*len(used))
	// Two-slice Huffman build: leaves sorted by frequency, then a merge queue.
	type weighted struct {
		weight int
		index  int
	}
	leaves := make([]weighted, 0, len(used))
	for _, symbol := range used {
		nodes = append(nodes, node{left: none, right: none, symbol: symbol})
		leaves = append(leaves, weighted{weight: freq[symbol], index: len(nodes) - 1})
	}
	// Sort leaves by weight (insertion-friendly: frequencies are few hundred at
	// most, and this keeps the build deterministic for ties).
	for i := 1; i < len(leaves); i++ {
		for j := i; j > 0 && leaves[j].weight < leaves[j-1].weight; j-- {
			leaves[j], leaves[j-1] = leaves[j-1], leaves[j]
		}
	}
	queue := make([]weighted, 0, len(used))
	nextLeaf, nextQueued := 0, 0
	takeSmallest := func() weighted {
		if nextLeaf < len(leaves) && (nextQueued >= len(queue) || leaves[nextLeaf].weight <= queue[nextQueued].weight) {
			nextLeaf++
			return leaves[nextLeaf-1]
		}
		nextQueued++
		return queue[nextQueued-1]
	}
	for merges := 0; merges < len(leaves)-1; merges++ {
		first, second := takeSmallest(), takeSmallest()
		nodes = append(nodes, node{left: first.index, right: second.index, symbol: none})
		queue = append(queue, weighted{weight: first.weight + second.weight, index: len(nodes) - 1})
	}
	depths := make([]int, len(nodes))
	var walk func(index, depth int)
	walk = func(index, depth int) {
		depths[index] = depth
		if nodes[index].symbol != none {
			return
		}
		walk(nodes[index].left, depth+1)
		walk(nodes[index].right, depth+1)
	}
	if len(nodes) > 0 {
		walk(len(nodes)-1, 0)
	}
	lengths := make([]uint8, len(freq))
	for index, symbol := range used {
		depth := depths[index]
		if depth == 0 {
			depth = 1
		}
		lengths[symbol] = uint8(depth)
	}
	return lengths
}

// fixedLengths returns a complete fixed-length code over used, padded with
// unused symbols so the code is complete.
func fixedLengths(used []int, maxBits int) []uint8 {
	maxSymbol := 0
	for _, symbol := range used {
		maxSymbol = max(maxSymbol, symbol)
	}
	bits := 1
	for bits < maxBits && 1<<bits < len(used) {
		bits++
	}
	lengths := make([]uint8, maxSymbol+1)
	for _, symbol := range used {
		lengths[symbol] = uint8(bits)
	}
	padding := 1 << bits
	padding -= len(used)
	for candidate := 0; padding > 0 && candidate <= maxSymbol; candidate++ {
		if lengths[candidate] == 0 {
			lengths[candidate] = uint8(bits)
			padding--
		}
	}
	// Any remaining padding symbols extend the alphabet.
	for candidate := maxSymbol + 1; padding > 0; candidate++ {
		lengths = append(lengths, uint8(bits))
		padding--
	}
	return lengths
}

// canonicalCodes derives canonical code values from lengths, exactly as the
// decoder does.
func canonicalCodes(lengths []uint8, maxBits int) []uint32 {
	counts := make([]uint32, maxBits+2)
	for _, length := range lengths {
		if length > 0 {
			counts[length]++
		}
	}
	next := make([]uint32, maxBits+2)
	code := uint32(0)
	for bits := 1; bits <= maxBits; bits++ {
		code = (code + counts[bits-1]) << 1
		next[bits] = code
	}
	codes := make([]uint32, len(lengths))
	for symbol, length := range lengths {
		if length > 0 {
			codes[symbol] = next[length]
			next[length]++
		}
	}
	return codes
}

// writeTree writes one channel's Huffman tree (spec section 5.2.2).
func (h *vp8lHuffman) writeTree(w *vp8lBitWriter) {
	if len(h.simple) > 0 {
		w.writeBits(1, 1) // simple code
		w.writeBits(uint32(len(h.simple)-1), 1)
		first := uint32(h.simple[0])
		if first < 2 {
			w.writeBits(0, 1)
			w.writeBits(first, 1)
		} else {
			w.writeBits(1, 1)
			w.writeBits(first, 8)
		}
		if len(h.simple) == 2 {
			w.writeBits(uint32(h.simple[1]), 8)
		}
		return
	}
	w.writeBits(0, 1) // full code follows
	tokens := lengthCodeTokens(h.lengths)
	freq := make([]int, len(vp8lCodeLengthCodeOrder))
	for _, token := range tokens {
		freq[token.symbol]++
	}
	// The code-length code is always described by 3-bit lengths, so it needs a
	// complete code: Huffman when short enough, otherwise a fixed-length code.
	lengthCode := vp8lFullHuffman(freq, 7)
	written := 4
	for index, symbol := range vp8lCodeLengthCodeOrder {
		if int(symbol) < len(lengthCode.lengths) && lengthCode.lengths[symbol] != 0 {
			written = max(written, index+1)
		}
	}
	w.writeBits(uint32(written-4), 4)
	for index := 0; index < written; index++ {
		symbol := vp8lCodeLengthCodeOrder[index]
		if int(symbol) < len(lengthCode.lengths) {
			w.writeBits(uint32(lengthCode.lengths[symbol]), 3)
		} else {
			w.writeBits(0, 3)
		}
	}
	w.writeBits(0, 1) // no max_symbol shortcut: every length follows
	for _, token := range tokens {
		lengthCode.emit(w, int(token.symbol))
		w.writeBits(token.extra, token.extraBits)
	}
}

// vp8lLengthToken is one symbol of the run-length-coded code-length stream.
type vp8lLengthToken struct {
	symbol    uint8
	extra     uint32
	extraBits uint
}

// lengthCodeTokens run-length encodes code lengths: 16 repeats the previous
// non-zero length, 17/18 repeat zeroes.
func lengthCodeTokens(lengths []uint8) []vp8lLengthToken {
	var tokens []vp8lLengthToken
	for index := 0; index < len(lengths); {
		length := lengths[index]
		run := 1
		for index+run < len(lengths) && lengths[index+run] == length {
			run++
		}
		index += run
		if length == 0 {
			for run > 0 {
				switch {
				case run >= 11:
					count := min(run, 138)
					tokens = append(tokens, vp8lLengthToken{symbol: 18, extra: uint32(count - 11), extraBits: 7})
					run -= count
				case run >= 3:
					count := min(run, 10)
					tokens = append(tokens, vp8lLengthToken{symbol: 17, extra: uint32(count - 3), extraBits: 3})
					run -= count
				default:
					tokens = append(tokens, vp8lLengthToken{symbol: 0})
					run--
				}
			}
			continue
		}
		tokens = append(tokens, vp8lLengthToken{symbol: length})
		rest := run - 1
		for rest >= 3 {
			count := min(rest, 6)
			tokens = append(tokens, vp8lLengthToken{symbol: 16, extra: uint32(count - 3), extraBits: 2})
			rest -= count
		}
		for ; rest > 0; rest-- {
			tokens = append(tokens, vp8lLengthToken{symbol: length})
		}
	}
	return tokens
}

// vp8lLZ77Param encodes a length or distance value as its symbol plus extra
// bits (the inverse of the decoder's lz77Param).
func vp8lLZ77Param(value int) (symbol int, extra uint32, extraBits uint) {
	for symbol = 0; symbol < vp8lNumDistanceCodes; symbol++ {
		low, high := vp8lLZ77Range(symbol)
		if value >= low && value <= high {
			return symbol, uint32(value - low), extraBitsFor(symbol)
		}
	}
	return 0, 0, 0
}

// vp8lLZ77Range is the inclusive value range of one LZ77 parameter symbol.
func vp8lLZ77Range(symbol int) (int, int) {
	if symbol < 4 {
		return symbol + 1, symbol + 1
	}
	extraBits := (symbol - 2) >> 1
	offset := (2 + symbol&1) << extraBits
	return offset + 1, offset + 1<<extraBits
}

func extraBitsFor(symbol int) uint {
	if symbol < 4 {
		return 0
	}
	return uint((symbol - 2) >> 1)
}

// vp8lPixelToken is one literal pixel or one backward-reference run.
type vp8lPixelToken struct {
	px       uint32 // RGBA packed as r<<24 | g<<16 | b<<8 | a
	length   int    // 0 for a literal, otherwise the run length (>= 2)
	distance int    // backward distance in pixels for a run
}

// encodeWebPLossless writes a VP8L WebP file for an NRGBA image.
//
// Transform order (as written to the stream): predictor transform first, then
// subtract-green. The decoder applies their inverses in reverse order, so the
// residual the entropy coder sees is the prediction error with the green
// channel subtracted from red and blue.
func encodeWebPLossless(img *image.NRGBA) ([]byte, error) {
	payload, err := vp8lImagePayload(img, true)
	if err != nil {
		return nil, err
	}

	out := make([]byte, 0, len(payload)+20)
	out = append(out, "RIFF"...)
	var size [4]byte
	binary.LittleEndian.PutUint32(size[:], uint32(4+8+len(payload)+len(payload)%2))
	out = append(out, size[:]...)
	out = append(out, "WEBP"...)
	out = append(out, "VP8L"...)
	binary.LittleEndian.PutUint32(size[:], uint32(len(payload)))
	out = append(out, size[:]...)
	out = append(out, payload...)
	if len(payload)%2 == 1 {
		out = append(out, 0) // chunk padding
	}
	return out, nil
}

// vp8lImagePayload writes a VP8L bitstream for one NRGBA raster. withHeader
// controls the five-byte image header: a VP8L chunk carries it, while the ALPH
// chunk of a lossy file does not, because its decoder synthesises the header
// from the canvas size.
func vp8lImagePayload(img *image.NRGBA, withHeader bool) ([]byte, error) {
	rect := img.Rect
	width, height := rect.Dx(), rect.Dy()
	if width <= 0 || height <= 0 || width > 1<<14 || height > 1<<14 {
		return nil, errors.New("image encoding requires a 1..16384 pixel extent")
	}
	hasAlpha := false
	pixels := make([]uint32, 0, width*height)
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			offset := img.PixOffset(x, y)
			r, g, b, a := img.Pix[offset], img.Pix[offset+1], img.Pix[offset+2], img.Pix[offset+3]
			if a != 0xff {
				hasAlpha = true
			}
			pixels = append(pixels, uint32(r)<<24|uint32(g)<<16|uint32(b)<<8|uint32(a))
		}
	}

	tileModes, _, _ := choosePredictorModes(pixels, width, height)
	predicted := applyPredictor(pixels, width, height, tileModes)
	for index, px := range predicted {
		r, g, b := int(px>>24&0xff), int(px>>16&0xff), int(px>>8&0xff)
		predicted[index] = uint32(uint8(r-g))<<24 | uint32(uint8(g))<<16 | uint32(uint8(b-g))<<8 | px&0xff
	}

	tilePixels := make([]uint32, len(tileModes))
	for index, mode := range tileModes {
		tilePixels[index] = uint32(mode&0x0f) << 16 // green channel holds the mode
	}

	w := &vp8lBitWriter{buf: make([]byte, 0, 1024)}
	if withHeader {
		w.writeBits(0x2f, 8) // signature
		w.writeBits(uint32(width-1), 14)
		w.writeBits(uint32(height-1), 14)
		if hasAlpha {
			w.writeBits(1, 1)
		} else {
			w.writeBits(0, 1)
		}
		w.writeBits(0, 3) // version
	}
	w.writeBits(1, 1) // predictor transform follows
	w.writeBits(vp8lTransformPredictor, 2)
	w.writeBits(uint32(vp8lPredictorTileBits-2), 3)
	writeVP8LPix(w, tokenizeVP8L(tilePixels, tileWidthForModeImage(width)), false)
	w.writeBits(1, 1) // subtract-green transform follows
	w.writeBits(vp8lTransformSubtractGreen, 2)
	w.writeBits(0, 1) // no further transforms
	writeVP8LPix(w, tokenizeVP8L(predicted, width), true)
	return w.finish(), nil
}

// tileWidthForModeImage is the width of the predictor mode image.
func tileWidthForModeImage(width int) int {
	return (width + 1<<vp8lPredictorTileBits - 1) >> vp8lPredictorTileBits
}

// writeVP8LPix writes one entropy-coded pixel stream (spec section 5.2.2):
// no color cache, an optional single-group meta image, the five channel
// trees, then the tokens.
func writeVP8LPix(w *vp8lBitWriter, tokens []vp8lPixelToken, topLevel bool) {
	greenFreq := make([]int, vp8lGreenAlphabet)
	redFreq := make([]int, vp8lNumLiteralCodes)
	blueFreq := make([]int, vp8lNumLiteralCodes)
	alphaFreq := make([]int, vp8lNumLiteralCodes)
	distanceFreq := make([]int, vp8lNumDistanceCodes)
	for _, token := range tokens {
		if token.length == 0 {
			greenFreq[int(token.px>>16&0xff)]++
			redFreq[int(token.px>>24&0xff)]++
			blueFreq[int(token.px>>8&0xff)]++
			alphaFreq[int(token.px&0xff)]++
			continue
		}
		lengthSymbol, _, _ := vp8lLZ77Param(token.length)
		greenFreq[vp8lNumLiteralCodes+lengthSymbol]++
		distanceSymbol, _, _ := vp8lLZ77Param(token.distance + 120)
		distanceFreq[distanceSymbol]++
	}
	w.writeBits(0, 1) // no color cache
	if topLevel {
		w.writeBits(0, 1) // a single Huffman group
	}
	green := vp8lChannelHuffman(greenFreq)
	red := vp8lChannelHuffman(redFreq)
	blue := vp8lChannelHuffman(blueFreq)
	alpha := vp8lChannelHuffman(alphaFreq)
	distance := vp8lChannelHuffman(distanceFreq)
	green.writeTree(w)
	red.writeTree(w)
	blue.writeTree(w)
	alpha.writeTree(w)
	distance.writeTree(w)
	for _, token := range tokens {
		if token.length == 0 {
			green.emit(w, int(token.px>>16&0xff))
			red.emit(w, int(token.px>>24&0xff))
			blue.emit(w, int(token.px>>8&0xff))
			alpha.emit(w, int(token.px&0xff))
			continue
		}
		lengthSymbol, lengthExtra, lengthBits := vp8lLZ77Param(token.length)
		green.emit(w, vp8lNumLiteralCodes+lengthSymbol)
		w.writeBits(lengthExtra, lengthBits)
		distanceSymbol, distanceExtra, distanceBits := vp8lLZ77Param(token.distance + 120)
		distance.emit(w, distanceSymbol)
		w.writeBits(distanceExtra, distanceBits)
	}
}

// choosePredictorModes picks one predictor per tile, minimizing the sum of
// absolute channel residuals against the OPAQUE_BLACK, LEFT, TOP and SELECT
// predictors (the four that matter for flat and banded content).
func choosePredictorModes(pixels []uint32, width, height int) ([]int, int, int) {
	tileWidth := (width + 1<<vp8lPredictorTileBits - 1) >> vp8lPredictorTileBits
	tileHeight := (height + 1<<vp8lPredictorTileBits - 1) >> vp8lPredictorTileBits
	modes := make([]int, tileWidth*tileHeight)
	candidates := [8]int{0, 1, 2, 3, 4, 6, 7, 11}
	for tileY := 0; tileY < tileHeight; tileY++ {
		for tileX := 0; tileX < tileWidth; tileX++ {
			best, bestCost := candidates[0], -1
			for _, mode := range candidates {
				cost := 0
				for y := tileY << vp8lPredictorTileBits; y < min((tileY+1)<<vp8lPredictorTileBits, height); y++ {
					for x := tileX << vp8lPredictorTileBits; x < min((tileX+1)<<vp8lPredictorTileBits, width); x++ {
						cost += predictorCost(pixels, width, x, y, mode)
					}
				}
				if bestCost < 0 || cost < bestCost {
					best, bestCost = mode, cost
				}
			}
			modes[tileY*tileWidth+tileX] = best
		}
	}
	return modes, tileWidth, tileHeight
}

// predictorCost is the sum of absolute residuals for one pixel under mode.
func predictorCost(pixels []uint32, width, x, y, mode int) int {
	prediction := predictPixel(pixels, width, x, y, mode)
	px := pixels[y*width+x]
	cost := 0
	for shift := uint(0); shift < 32; shift += 8 {
		diff := int(uint8(px>>shift&0xff)) - int(uint8(prediction>>shift&0xff))
		cost += absInt(diff)
	}
	return cost
}

// predictPixel is the predictor for one pixel under mode, reading the
// reconstructed (original) neighbours, exactly as the decoder's
// inversePredictor does.
func predictPixel(pixels []uint32, width, x, y, mode int) uint32 {
	if x == 0 && y == 0 {
		return 0x000000ff // mode 0
	}
	if y == 0 {
		return pixels[y*width+x-1] // mode 1
	}
	if x == 0 {
		return pixels[(y-1)*width] // mode 2
	}
	left := pixels[y*width+x-1]
	top := pixels[(y-1)*width+x]
	topLeft := pixels[(y-1)*width+x-1]
	switch mode {
	case 0:
		return 0x000000ff
	case 1:
		return left
	case 2:
		return top
	case 3:
		if x+1 < width {
			return pixels[(y-1)*width+x+1]
		}
		return top
	case 4:
		return topLeft
	case 6:
		return average2(left, topLeft)
	case 7:
		return average2(left, top)
	case 11: // SELECT: distances over the unsigned byte values
		leftDistance, topDistance := 0, 0
		for shift := uint(0); shift < 32; shift += 8 {
			leftDistance += absInt(int(topLeft>>shift&0xff) - int(top>>shift&0xff))
			topDistance += absInt(int(topLeft>>shift&0xff) - int(left>>shift&0xff))
		}
		if leftDistance < topDistance {
			return left
		}
		return top
	}
	return top
}

func average2(first, second uint32) uint32 {
	var out uint32
	for shift := uint(0); shift < 32; shift += 8 {
		out |= uint32((int(first>>shift&0xff)+int(second>>shift&0xff))/2) << shift
	}
	return out
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

// applyPredictor replaces every pixel with its prediction residual, using the
// per-tile modes and the original neighbours as predictions.
func applyPredictor(pixels []uint32, width, height int, modes []int) []uint32 {
	tileWidth := (width + 1<<vp8lPredictorTileBits - 1) >> vp8lPredictorTileBits
	residuals := make([]uint32, len(pixels))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			mode := 2
			switch {
			case x == 0 && y == 0:
				mode = 0
			case y == 0:
				mode = 1
			case x == 0:
				mode = 2
			default:
				mode = modes[(y>>vp8lPredictorTileBits)*tileWidth+(x>>vp8lPredictorTileBits)]
			}
			prediction := predictPixel(pixels, width, x, y, mode)
			px := pixels[y*width+x]
			var residual uint32
			for shift := uint(0); shift < 32; shift += 8 {
				residual |= uint32(uint8(px>>shift&0xff)-uint8(prediction>>shift&0xff)) << shift
			}
			residuals[y*width+x] = residual
		}
	}
	return residuals
}

// tokenizeVP8L turns transformed pixels into literals and backward-reference
// runs. Two distances are considered: 1 (flat fills, the dominant content of
// alpha sources) and the image width (repeated rows). A general LZ77 search is
// deliberately absent — see the file comment.
func tokenizeVP8L(pixels []uint32, width int) []vp8lPixelToken {
	tokens := make([]vp8lPixelToken, 0, len(pixels)/4+1)
	matchLength := func(index, distance int) int {
		if index < distance || pixels[index-distance] != pixels[index] {
			return 0
		}
		run := 1
		for index+run < len(pixels) && run < vp8lMaxRLELength && pixels[index+run] == pixels[index+run-distance] {
			run++
		}
		return run
	}
	for index := 0; index < len(pixels); {
		bestDistance, bestLength := 0, 0
		for _, distance := range [2]int{1, width} {
			if distance <= 0 || index < distance {
				continue
			}
			if run := matchLength(index, distance); run > bestLength {
				bestDistance, bestLength = distance, run
			}
		}
		if bestLength >= 4 {
			tokens = append(tokens, vp8lPixelToken{px: pixels[index], length: bestLength, distance: bestDistance})
			index += bestLength
			continue
		}
		tokens = append(tokens, vp8lPixelToken{px: pixels[index]})
		index++
	}
	return tokens
}
