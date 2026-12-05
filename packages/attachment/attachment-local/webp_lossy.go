// Go-only: a lossy WebP (VP8 key frame) encoder, the counterpart of the
// lossless VP8L encoder in webp_encode.go.
//
// DSH encodes every source that carries alpha as lossy WebP through Sharp
// (libvips + libwebp) at the ladder qualities 85/75/60 with a fixed effort of
// 0. This file writes that other WebP bitstream, VP8, so the alpha path trades
// size for fidelity the way DSH does instead of always paying for lossless.
//
// Scope (RFC 6386, key frames only):
//
//   - one token partition, no segmentation, no loop filter (level 0), no
//     coefficient probability updates (the default tables are used), and a
//     skip flag for macroblocks whose coefficients all quantise to zero;
//   - per macroblock either 16x16 intra prediction with the 16-point
//     Walsh-Hadamard transform on the block DC values, or 4x4 intra prediction
//     with the plain 4x4 DCT; 8x8 chroma prediction with the 4x4 DCT per
//     quadrant;
//   - alpha is stored in an ALPH chunk compressed with the VP8L writer from
//     webp_encode.go, which is lossless, the way libwebp stores it.
//
// The bitstream is written against the reference decoder in
// golang.org/x/image/vp8: the prediction functions, the workspace layout, the
// dequantisation factors and the entropy contexts below are transcriptions of
// that decoder (BSD licensed, The Go Authors), so the encoder's own
// reconstruction is bit-identical to what a decoder produces. That equality is
// what keeps intra prediction from drifting: a skipped macroblock only decodes
// correctly if the encoder predicted from exactly the samples the decoder has.
//
// Deviations from libwebp are about size rather than validity (see PARITY.md):
// the loop filter is off, there is no segmentation with per-segment
// quantisers, no probability refinement, and modes are chosen by SAD instead
// of a rate-distortion search. The quantiser index per ladder quality was
// measured from libwebp output rather than guessed.

package attachmentlocal

import (
	"encoding/binary"
	"errors"
	"image"
	"math"
)

// vp8QualityBaseQuant maps a ladder quality to the base quantiser index
// libwebp picks for it at effort 0. Measured by decoding the frame header of
// libwebp output (Pillow 12.2.0, libwebp) for a photo-like gradient, a flat
// screenshot and uniform noise: the observed index is 16..20 at quality 85,
// 30..36 at 75 and 39..45 at 60, so these are the midpoints. libwebp varies
// the index with the content amplitude inside that spread; a single index per
// quality is this encoder's simplification.
var vp8QualityBaseQuant = []struct{ quality, baseQuant int }{
	{0, 127},
	{20, 96},
	{35, 72},
	{50, 48},
	{60, 41},
	{75, 32},
	{85, 18},
	{90, 11},
	{100, 4},
}

// vp8BaseQuantFor returns the base quantiser index for a ladder quality.
func vp8BaseQuantFor(quality int) int {
	if quality <= vp8QualityBaseQuant[0].quality {
		return vp8QualityBaseQuant[0].baseQuant
	}
	for i := 1; i < len(vp8QualityBaseQuant); i++ {
		high := vp8QualityBaseQuant[i]
		if quality > high.quality {
			continue
		}
		low := vp8QualityBaseQuant[i-1]
		span := high.quality - low.quality
		step := high.baseQuant - low.baseQuant
		return low.baseQuant + step*(quality-low.quality)/span
	}
	return vp8QualityBaseQuant[len(vp8QualityBaseQuant)-1].baseQuant
}

// vp8Quant holds the dequantisation factors the decoder derives from the base
// index (parseQuant in x/image/vp8). The chroma deltas are libwebp's: it codes
// chroma DC finer and chroma AC coarser than luma, which saves bits at no
// visible cost.
type vp8Quant struct {
	y1dc, y1ac int
	y2dc, y2ac int
	uvdc, uvac int
}

const (
	vp8LumaDCDelta   = 0
	vp8WHTDCDelta    = 0
	vp8WHTACDelta    = 0
	vp8ChromaDCDelta = -2
	vp8ChromaACDelta = 6
)

// vp8QuantForBase computes the dequantisation factors for base index q.
func vp8QuantForBase(q int) vp8Quant {
	y2ac := vp8DequantAC[clip(q+vp8WHTACDelta, 0, 127)] * 155 / 100
	if y2ac < 8 {
		y2ac = 8
	}
	return vp8Quant{
		y1dc: vp8DequantDC[clip(q+vp8LumaDCDelta, 0, 127)],
		y1ac: vp8DequantAC[clip(q, 0, 127)],
		y2dc: vp8DequantDC[clip(q+vp8WHTDCDelta, 0, 127)] * 2,
		y2ac: y2ac,
		uvdc: vp8DequantDC[clip(q+vp8ChromaDCDelta, 0, 117)],
		uvac: vp8DequantAC[clip(q+vp8ChromaACDelta, 0, 127)],
	}
}

// vp8Prediction modes (section 11). The DC variants are the edge-specific
// forms the decoder substitutes for a plain DC predictor.
const (
	vp8PredDC = iota
	vp8PredTM
	vp8PredVE
	vp8PredHE
	vp8PredRD
	vp8PredVR
	vp8PredLD
	vp8PredVL
	vp8PredHD
	vp8PredHU
	vp8PredDCTop
	vp8PredDCLeft
	vp8PredDCTopLeft
)

// vp8Block is the per-macroblock entropy state the decoder keeps for the block
// to the left and for the blocks above (type mb in x/image/vp8).
type vp8Block struct {
	pred   [4]uint8
	nzMask uint8
	nzY16  uint8
}

// vp8BoolWriter is the arithmetic encoder matching the decoder in
// x/image/vp8 (RFC 6386 chapter 7).
//
// The decoder keeps a code value C inside a range R and narrows both with each
// symbol; a renormalisation shifts C left and pulls the next stream bit in at
// the bottom. Because those bits enter at the low end, an encoder cannot emit
// greedily: it has to know the whole code value first. This writer therefore
// keeps the *set* of code values still compatible with the symbols written so
// far as an integer interval [lo, hi] (exactly the decoder's own integer
// arithmetic), records what every symbol did, and then walks the symbols
// backwards from a chosen code value to recover the stream bits. That is a
// direct inverse of the decoder rather than an approximation of it, so the
// bytes a decoder reads back are exactly the symbols the encoder asked for.
type vp8BoolWriter struct {
	steps []vp8BoolStep
	lo    uint32
	hi    uint32
	rng   uint32
	// inconsistent records that the requested symbols cannot be expressed.
	inconsistent bool
}

// vp8BoolStep is one symbol's effect on the decoder state.
type vp8BoolStep struct {
	split  uint8
	bit    uint8
	shifts uint8
}

func newVP8BoolWriter(capacity int) *vp8BoolWriter {
	return &vp8BoolWriter{steps: make([]vp8BoolStep, 0, capacity), lo: 0, hi: 255, rng: 255}
}

// writeBit codes one bit with the given probability of zero.
func (w *vp8BoolWriter) writeBit(bit int, prob uint8) {
	split := uint32(1 + (w.rng-1)*uint32(prob)>>8)
	if bit != 0 {
		if w.lo < split {
			w.lo = split
		}
		w.lo -= split
		w.hi -= split
		w.rng -= split
	} else {
		if w.hi >= split {
			w.hi = split - 1
		}
		w.rng = split
	}
	if w.lo > w.hi {
		w.inconsistent = true
	}
	shifts := uint8(0)
	for w.rng < 128 {
		w.rng <<= 1
		shifts++
	}
	w.steps = append(w.steps, vp8BoolStep{uint8(split), uint8(bit), shifts})
	for i := uint8(0); i < shifts; i++ {
		w.lo <<= 1
		w.hi = w.hi<<1 | 1
	}
}

// writeUint codes an n-bit unsigned value most-significant bit first.
func (w *vp8BoolWriter) writeUint(prob uint8, n uint, value uint32) {
	for i := int(n) - 1; i >= 0; i-- {
		w.writeBit(int(value>>uint(i)&1), prob)
	}
}

// writeOptionalInt writes the "present" bit plus an n-bit magnitude and sign,
// the shape readOptionalInt expects.
func (w *vp8BoolWriter) writeOptionalInt(value int, bits uint) {
	if value == 0 {
		w.writeBit(0, 128)
		return
	}
	w.writeBit(1, 128)
	magnitude := value
	if magnitude < 0 {
		magnitude = -magnitude
	}
	w.writeUint(128, bits, uint32(magnitude))
	if value < 0 {
		w.writeBit(1, 128)
	} else {
		w.writeBit(0, 128)
	}
}

// finish recovers the stream and packs it into bytes. The four trailing zero
// bytes are the lookahead the decoder reads past the last symbol.
func (w *vp8BoolWriter) finish() []byte {
	c := (w.lo + w.hi) / 2
	bits := make([]byte, 0, len(w.steps)*2)
	for i := len(w.steps) - 1; i >= 0; i-- {
		step := w.steps[i]
		for s := uint8(0); s < step.shifts; s++ {
			bits = append(bits, byte(c&1))
			c >>= 1
		}
		if step.bit != 0 {
			c += uint32(step.split)
		}
	}
	// The stream is the initial code value (the decoder's first byte) followed
	// by the bits each renormalisation pulls in, in the order they arrived.
	stream := make([]byte, 0, len(bits)+1)
	for i := 7; i >= 0; i-- {
		stream = append(stream, byte(c>>uint(i)&1))
	}
	for i := len(bits) - 1; i >= 0; i-- {
		stream = append(stream, bits[i])
	}
	out := make([]byte, (len(stream)+7)/8+4)
	for i, bit := range stream {
		out[i/8] |= bit << uint(7-i%8)
	}
	return out
}

// vp8Planes is a YUV 4:2:0 plane set padded up to whole macroblocks.
type vp8Planes struct {
	y, cb, cr []uint8
	stride    int
	cstride   int
	mbw, mbh  int
}

func newVP8Planes(width, height int) *vp8Planes {
	mbw := (width + 15) >> 4
	mbh := (height + 15) >> 4
	return &vp8Planes{
		y:       make([]uint8, mbw*16*mbh*16),
		cb:      make([]uint8, mbw*8*mbh*8),
		cr:      make([]uint8, mbw*8*mbh*8),
		stride:  mbw * 16,
		cstride: mbw * 8,
		mbw:     mbw,
		mbh:     mbh,
	}
}

// clip clamps an integer to [low, high].
func clip(value, low, high int) int {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

// clip8 clamps an integer to a pixel value.
func clip8(value int32) uint8 {
	if value < 0 {
		return 0
	}
	if value > 255 {
		return 255
	}
	return uint8(value)
}

// vp8Encoder holds the state of one frame being coded.
type vp8Encoder struct {
	width, height int
	planes        *vp8Planes
	source        *vp8Planes
	quant         vp8Quant
	// ybr is the reconstruction workspace, laid out exactly as the decoder's
	// (see reconstruct.go in x/image/vp8).
	ybr      [26][32]uint8
	left     vp8Block
	up       []vp8Block
	fp       *vp8BoolWriter
	op       *vp8BoolWriter
	useSkip  bool
	skipProb uint8
	predProb [10][10][9]uint8
	// Per-macroblock state.
	useY16  bool
	predY16 uint8
	predC8  uint8
	predY4  [4][4]uint8
	levels  [25][16]int32
	wht     [16]int32
	flat    bool
}

func (e *vp8Encoder) mbw() int { return e.planes.mbw }
func (e *vp8Encoder) mbh() int { return e.planes.mbh }

// prepareWorkspace fills the borders of the reconstruction workspace for one
// macroblock (prepareYBR in x/image/vp8).
func (e *vp8Encoder) prepareWorkspace(mbx, mby int) {
	if mbx == 0 {
		for y := 0; y < 17; y++ {
			e.ybr[y][7] = 0x81
		}
		for y := 17; y < 26; y++ {
			e.ybr[y][7] = 0x81
			e.ybr[y][23] = 0x81
		}
	} else {
		for y := 0; y < 17; y++ {
			e.ybr[y][7] = e.ybr[y][7+16]
		}
		for y := 17; y < 26; y++ {
			e.ybr[y][7] = e.ybr[y][15]
			e.ybr[y][23] = e.ybr[y][31]
		}
	}
	if mby == 0 {
		for x := 7; x < 28; x++ {
			e.ybr[0][x] = 0x7f
		}
		for x := 7; x < 16; x++ {
			e.ybr[17][x] = 0x7f
		}
		for x := 23; x < 32; x++ {
			e.ybr[17][x] = 0x7f
		}
	} else {
		row := (16*mby-1)*e.planes.stride + 16*mbx
		for i := 0; i < 16; i++ {
			e.ybr[0][8+i] = e.planes.y[row+i]
		}
		crow := (8*mby-1)*e.planes.cstride + 8*mbx
		for i := 0; i < 8; i++ {
			e.ybr[17][8+i] = e.planes.cb[crow+i]
			e.ybr[17][24+i] = e.planes.cr[crow+i]
		}
		if mbx == e.mbw()-1 {
			for i := 16; i < 20; i++ {
				e.ybr[0][8+i] = e.planes.y[row+15]
			}
		} else {
			for i := 16; i < 20; i++ {
				e.ybr[0][8+i] = e.planes.y[row+i]
			}
		}
	}
	for y := 4; y < 16; y += 4 {
		for x := 24; x < 28; x++ {
			e.ybr[y][x] = e.ybr[0][x]
		}
	}
}

// copyReconstruction writes the workspace back into the reconstruction planes
// (the tail of reconstruct in x/image/vp8).
func (e *vp8Encoder) copyReconstruction(mbx, mby int) {
	base := (16 * mby) * e.planes.stride
	for y := 0; y < 16; y++ {
		copy(e.planes.y[base+y*e.planes.stride+16*mbx:], e.ybr[1+y][8:24])
	}
	cbase := (8 * mby) * e.planes.cstride
	for y := 0; y < 8; y++ {
		copy(e.planes.cb[cbase+y*e.planes.cstride+8*mbx:], e.ybr[18+y][8:16])
		copy(e.planes.cr[cbase+y*e.planes.cstride+8*mbx:], e.ybr[18+y][24:32])
	}
}

// --- intra prediction (chapter 12), transcribed from x/image/vp8 ---

func (e *vp8Encoder) pred4(y, x int, mode uint8) {
	switch mode {
	case vp8PredDC:
		sum := uint32(4)
		for i := 0; i < 4; i++ {
			sum += uint32(e.ybr[y-1][x+i])
		}
		for j := 0; j < 4; j++ {
			sum += uint32(e.ybr[y+j][x-1])
		}
		avg := uint8(sum / 8)
		for j := 0; j < 4; j++ {
			for i := 0; i < 4; i++ {
				e.ybr[y+j][x+i] = avg
			}
		}
	case vp8PredTM:
		delta0 := -int32(e.ybr[y-1][x-1])
		for j := 0; j < 4; j++ {
			delta1 := delta0 + int32(e.ybr[y+j][x-1])
			for i := 0; i < 4; i++ {
				e.ybr[y+j][x+i] = uint8(clip(int(delta1)+int(e.ybr[y-1][x+i]), 0, 255))
			}
		}
	case vp8PredVE:
		a := int32(e.ybr[y-1][x-1])
		b := int32(e.ybr[y-1][x+0])
		c := int32(e.ybr[y-1][x+1])
		d := int32(e.ybr[y-1][x+2])
		f := int32(e.ybr[y-1][x+3])
		g := int32(e.ybr[y-1][x+4])
		abc := uint8((a + 2*b + c + 2) / 4)
		bcd := uint8((b + 2*c + d + 2) / 4)
		cde := uint8((c + 2*d + f + 2) / 4)
		def := uint8((d + 2*f + g + 2) / 4)
		for j := 0; j < 4; j++ {
			e.ybr[y+j][x+0] = abc
			e.ybr[y+j][x+1] = bcd
			e.ybr[y+j][x+2] = cde
			e.ybr[y+j][x+3] = def
		}
	case vp8PredHE:
		s := int32(e.ybr[y+3][x-1])
		r := int32(e.ybr[y+2][x-1])
		q := int32(e.ybr[y+1][x-1])
		p := int32(e.ybr[y+0][x-1])
		a := int32(e.ybr[y-1][x-1])
		ssr := uint8((s + 2*s + r + 2) / 4)
		srq := uint8((s + 2*r + q + 2) / 4)
		rqp := uint8((r + 2*q + p + 2) / 4)
		apq := uint8((a + 2*p + q + 2) / 4)
		for i := 0; i < 4; i++ {
			e.ybr[y+0][x+i] = apq
			e.ybr[y+1][x+i] = rqp
			e.ybr[y+2][x+i] = srq
			e.ybr[y+3][x+i] = ssr
		}
	case vp8PredRD:
		s := int32(e.ybr[y+3][x-1])
		r := int32(e.ybr[y+2][x-1])
		q := int32(e.ybr[y+1][x-1])
		p := int32(e.ybr[y+0][x-1])
		a := int32(e.ybr[y-1][x-1])
		b := int32(e.ybr[y-1][x+0])
		c := int32(e.ybr[y-1][x+1])
		d := int32(e.ybr[y-1][x+2])
		f := int32(e.ybr[y-1][x+3])
		srq := uint8((s + 2*r + q + 2) / 4)
		rqp := uint8((r + 2*q + p + 2) / 4)
		qpa := uint8((q + 2*p + a + 2) / 4)
		pab := uint8((p + 2*a + b + 2) / 4)
		abc := uint8((a + 2*b + c + 2) / 4)
		bcd := uint8((b + 2*c + d + 2) / 4)
		cde := uint8((c + 2*d + f + 2) / 4)
		e.ybr[y+0][x+0], e.ybr[y+0][x+1], e.ybr[y+0][x+2], e.ybr[y+0][x+3] = pab, abc, bcd, cde
		e.ybr[y+1][x+0], e.ybr[y+1][x+1], e.ybr[y+1][x+2], e.ybr[y+1][x+3] = qpa, pab, abc, bcd
		e.ybr[y+2][x+0], e.ybr[y+2][x+1], e.ybr[y+2][x+2], e.ybr[y+2][x+3] = rqp, qpa, pab, abc
		e.ybr[y+3][x+0], e.ybr[y+3][x+1], e.ybr[y+3][x+2], e.ybr[y+3][x+3] = srq, rqp, qpa, pab
	case vp8PredVR:
		r := int32(e.ybr[y+2][x-1])
		q := int32(e.ybr[y+1][x-1])
		p := int32(e.ybr[y+0][x-1])
		a := int32(e.ybr[y-1][x-1])
		b := int32(e.ybr[y-1][x+0])
		c := int32(e.ybr[y-1][x+1])
		d := int32(e.ybr[y-1][x+2])
		f := int32(e.ybr[y-1][x+3])
		ab := uint8((a + b + 1) / 2)
		bc := uint8((b + c + 1) / 2)
		cd := uint8((c + d + 1) / 2)
		de := uint8((d + f + 1) / 2)
		rqp := uint8((r + 2*q + p + 2) / 4)
		qpa := uint8((q + 2*p + a + 2) / 4)
		pab := uint8((p + 2*a + b + 2) / 4)
		abc := uint8((a + 2*b + c + 2) / 4)
		bcd := uint8((b + 2*c + d + 2) / 4)
		cde := uint8((c + 2*d + f + 2) / 4)
		e.ybr[y+0][x+0], e.ybr[y+0][x+1], e.ybr[y+0][x+2], e.ybr[y+0][x+3] = ab, bc, cd, de
		e.ybr[y+1][x+0], e.ybr[y+1][x+1], e.ybr[y+1][x+2], e.ybr[y+1][x+3] = pab, abc, bcd, cde
		e.ybr[y+2][x+0], e.ybr[y+2][x+1], e.ybr[y+2][x+2], e.ybr[y+2][x+3] = qpa, ab, bc, cd
		e.ybr[y+3][x+0], e.ybr[y+3][x+1], e.ybr[y+3][x+2], e.ybr[y+3][x+3] = rqp, pab, abc, bcd
	case vp8PredLD:
		a := int32(e.ybr[y-1][x+0])
		b := int32(e.ybr[y-1][x+1])
		c := int32(e.ybr[y-1][x+2])
		d := int32(e.ybr[y-1][x+3])
		f := int32(e.ybr[y-1][x+4])
		g := int32(e.ybr[y-1][x+5])
		h := int32(e.ybr[y-1][x+6])
		i := int32(e.ybr[y-1][x+7])
		abc := uint8((a + 2*b + c + 2) / 4)
		bcd := uint8((b + 2*c + d + 2) / 4)
		cde := uint8((c + 2*d + f + 2) / 4)
		def := uint8((d + 2*f + g + 2) / 4)
		efg := uint8((f + 2*g + h + 2) / 4)
		fgh := uint8((g + 2*h + i + 2) / 4)
		ghi := uint8((h + 2*i + i + 2) / 4)
		e.ybr[y+0][x+0], e.ybr[y+0][x+1], e.ybr[y+0][x+2], e.ybr[y+0][x+3] = abc, bcd, cde, def
		e.ybr[y+1][x+0], e.ybr[y+1][x+1], e.ybr[y+1][x+2], e.ybr[y+1][x+3] = bcd, cde, def, efg
		e.ybr[y+2][x+0], e.ybr[y+2][x+1], e.ybr[y+2][x+2], e.ybr[y+2][x+3] = cde, def, efg, fgh
		e.ybr[y+3][x+0], e.ybr[y+3][x+1], e.ybr[y+3][x+2], e.ybr[y+3][x+3] = def, efg, fgh, ghi
	case vp8PredVL:
		a := int32(e.ybr[y-1][x+0])
		b := int32(e.ybr[y-1][x+1])
		c := int32(e.ybr[y-1][x+2])
		d := int32(e.ybr[y-1][x+3])
		f := int32(e.ybr[y-1][x+4])
		g := int32(e.ybr[y-1][x+5])
		h := int32(e.ybr[y-1][x+6])
		i := int32(e.ybr[y-1][x+7])
		ab := uint8((a + b + 1) / 2)
		bc := uint8((b + c + 1) / 2)
		cd := uint8((c + d + 1) / 2)
		de := uint8((d + f + 1) / 2)
		abc := uint8((a + 2*b + c + 2) / 4)
		bcd := uint8((b + 2*c + d + 2) / 4)
		cde := uint8((c + 2*d + f + 2) / 4)
		def := uint8((d + 2*f + g + 2) / 4)
		efg := uint8((f + 2*g + h + 2) / 4)
		fgh := uint8((g + 2*h + i + 2) / 4)
		e.ybr[y+0][x+0], e.ybr[y+0][x+1], e.ybr[y+0][x+2], e.ybr[y+0][x+3] = ab, bc, cd, de
		e.ybr[y+1][x+0], e.ybr[y+1][x+1], e.ybr[y+1][x+2], e.ybr[y+1][x+3] = abc, bcd, cde, def
		e.ybr[y+2][x+0], e.ybr[y+2][x+1], e.ybr[y+2][x+2], e.ybr[y+2][x+3] = bc, cd, de, efg
		e.ybr[y+3][x+0], e.ybr[y+3][x+1], e.ybr[y+3][x+2], e.ybr[y+3][x+3] = bcd, cde, def, fgh
	case vp8PredHD:
		s := int32(e.ybr[y+3][x-1])
		r := int32(e.ybr[y+2][x-1])
		q := int32(e.ybr[y+1][x-1])
		p := int32(e.ybr[y+0][x-1])
		a := int32(e.ybr[y-1][x-1])
		b := int32(e.ybr[y-1][x+0])
		c := int32(e.ybr[y-1][x+1])
		d := int32(e.ybr[y-1][x+2])
		sr := uint8((s + r + 1) / 2)
		rq := uint8((r + q + 1) / 2)
		qp := uint8((q + p + 1) / 2)
		pa := uint8((p + a + 1) / 2)
		srq := uint8((s + 2*r + q + 2) / 4)
		rqp := uint8((r + 2*q + p + 2) / 4)
		qpa := uint8((q + 2*p + a + 2) / 4)
		pab := uint8((p + 2*a + b + 2) / 4)
		abc := uint8((a + 2*b + c + 2) / 4)
		bcd := uint8((b + 2*c + d + 2) / 4)
		e.ybr[y+0][x+0], e.ybr[y+0][x+1], e.ybr[y+0][x+2], e.ybr[y+0][x+3] = pa, pab, abc, bcd
		e.ybr[y+1][x+0], e.ybr[y+1][x+1], e.ybr[y+1][x+2], e.ybr[y+1][x+3] = qp, qpa, pa, pab
		e.ybr[y+2][x+0], e.ybr[y+2][x+1], e.ybr[y+2][x+2], e.ybr[y+2][x+3] = rq, rqp, qp, qpa
		e.ybr[y+3][x+0], e.ybr[y+3][x+1], e.ybr[y+3][x+2], e.ybr[y+3][x+3] = sr, srq, rq, rqp
	case vp8PredHU:
		s := int32(e.ybr[y+3][x-1])
		r := int32(e.ybr[y+2][x-1])
		q := int32(e.ybr[y+1][x-1])
		p := int32(e.ybr[y+0][x-1])
		pq := uint8((p + q + 1) / 2)
		qr := uint8((q + r + 1) / 2)
		rs := uint8((r + s + 1) / 2)
		pqr := uint8((p + 2*q + r + 2) / 4)
		qrs := uint8((q + 2*r + s + 2) / 4)
		rss := uint8((r + 2*s + s + 2) / 4)
		sss := uint8(s)
		e.ybr[y+0][x+0], e.ybr[y+0][x+1], e.ybr[y+0][x+2], e.ybr[y+0][x+3] = pq, pqr, qr, qrs
		e.ybr[y+1][x+0], e.ybr[y+1][x+1], e.ybr[y+1][x+2], e.ybr[y+1][x+3] = qr, qrs, rs, rss
		e.ybr[y+2][x+0], e.ybr[y+2][x+1], e.ybr[y+2][x+2], e.ybr[y+2][x+3] = rs, rss, sss, sss
		e.ybr[y+3][x+0], e.ybr[y+3][x+1], e.ybr[y+3][x+2], e.ybr[y+3][x+3] = sss, sss, sss, sss
	}
}

// predWide fills an n×n region from the top row, the left column and the
// corner sample (the 16x16 and 8x8 predictors).
func (e *vp8Encoder) predWide(y, x, n int, mode uint8) {
	switch mode {
	case vp8PredDC:
		sum := uint32(n)
		for i := 0; i < n; i++ {
			sum += uint32(e.ybr[y-1][x+i])
		}
		for j := 0; j < n; j++ {
			sum += uint32(e.ybr[y+j][x-1])
		}
		avg := uint8(sum / uint32(2*n))
		for j := 0; j < n; j++ {
			for i := 0; i < n; i++ {
				e.ybr[y+j][x+i] = avg
			}
		}
	case vp8PredTM:
		delta0 := -int32(e.ybr[y-1][x-1])
		for j := 0; j < n; j++ {
			delta1 := delta0 + int32(e.ybr[y+j][x-1])
			for i := 0; i < n; i++ {
				e.ybr[y+j][x+i] = uint8(clip(int(delta1)+int(e.ybr[y-1][x+i]), 0, 255))
			}
		}
	case vp8PredVE:
		for j := 0; j < n; j++ {
			for i := 0; i < n; i++ {
				e.ybr[y+j][x+i] = e.ybr[y-1][x+i]
			}
		}
	case vp8PredHE:
		for j := 0; j < n; j++ {
			for i := 0; i < n; i++ {
				e.ybr[y+j][x+i] = e.ybr[y+j][x-1]
			}
		}
	case vp8PredDCTop:
		// Only the left column exists (top row of the image).
		sum := uint32(n / 2)
		for j := 0; j < n; j++ {
			sum += uint32(e.ybr[y+j][x-1])
		}
		avg := uint8(sum / uint32(n))
		for j := 0; j < n; j++ {
			for i := 0; i < n; i++ {
				e.ybr[y+j][x+i] = avg
			}
		}
	case vp8PredDCLeft:
		// Only the top row exists (left column of the image).
		sum := uint32(n / 2)
		for i := 0; i < n; i++ {
			sum += uint32(e.ybr[y-1][x+i])
		}
		avg := uint8(sum / uint32(n))
		for j := 0; j < n; j++ {
			for i := 0; i < n; i++ {
				e.ybr[y+j][x+i] = avg
			}
		}
	case vp8PredDCTopLeft:
		for j := 0; j < n; j++ {
			for i := 0; i < n; i++ {
				e.ybr[y+j][x+i] = 0x80
			}
		}
	}
}

// edgeMode applies the DC variant the decoder picks for macroblocks on the
// image edge (checkTopLeftPred in x/image/vp8).
func (e *vp8Encoder) edgeMode(mbx, mby int, mode uint8) uint8 {
	if mode != vp8PredDC {
		return mode
	}
	if mbx == 0 {
		if mby == 0 {
			return vp8PredDCTopLeft
		}
		return vp8PredDCLeft
	}
	if mby == 0 {
		return vp8PredDCTop
	}
	return vp8PredDC
}

// --- forward and inverse transforms (section 14) ---

// vp8FTransform4x4 is the forward 4x4 DCT: the exact algebraic inverse of the
// decoder's integer inverse transform (inverseDCT4), so that a coefficient
// round trip through the decoder reproduces the residual.
//
// The decoder's 1-D inverse basis, with c1 = 85627/65536 and
// c2 = 35468/65536 (the constants in x/image/vp8), is
//
//	row 0: 1,   c1,     1,  c2
//	row 1: 1,   c2,    -1, -c1
//	row 2: 1,  -c2,    -1,  c1
//	row 3: 1,  -c1,     1, -c2
//
// so the forward transform is that matrix transposed, applied on both axes and
// halved (the inverse's 2-D gain is 16/8 = 2).
func vp8FTransform1D(a0, a1, a2, a3 int32) (int32, int32, int32, int32) {
	diff1 := a0 - a3
	diff2 := a1 - a2
	return a0 + a1 + a2 + a3,
		(85627*diff1 + 35468*diff2) >> 16,
		a0 - a1 - a2 + a3,
		(35468*diff1 - 85627*diff2) >> 16
}

// vp8FTransform4x4 transforms one 4x4 residual block to quantisable
// coefficients, indexed the way the decoder stores them (row-major).
func vp8FTransform4x4(residual *[16]int32, out *[16]int32) {
	var even [16]int32
	for c := 0; c < 4; c++ {
		t0, t1, t2, t3 := vp8FTransform1D(residual[0*4+c], residual[1*4+c], residual[2*4+c], residual[3*4+c])
		even[0*4+c], even[1*4+c], even[2*4+c], even[3*4+c] = t0, t1, t2, t3
	}
	for k := 0; k < 4; k++ {
		t0, t1, t2, t3 := vp8FTransform1D(even[k*4+0], even[k*4+1], even[k*4+2], even[k*4+3])
		out[k*4+0] = (t0 + 1) >> 1
		out[k*4+1] = (t1 + 1) >> 1
		out[k*4+2] = (t2 + 1) >> 1
		out[k*4+3] = (t3 + 1) >> 1
	}
}

// vp8FTransformWHT1D is the transpose of the decoder's inverse Walsh-Hadamard
// butterfly (inverseWHT16): a0 = x0+x3, a1 = x1+x2, a2 = x1-x2, a3 = x0-x3
// gives the inverse rows {sum, (a3+a2), (a0-a1), (a3-a2)}.
func vp8FTransformWHT1D(a0, a1, a2, a3 int32) (int32, int32, int32, int32) {
	return a0 + a1 + a2 + a3,
		a0 + a1 - a2 - a3,
		a0 - a1 - a2 + a3,
		a0 - a1 + a2 - a3
}

// vp8FTransformWHT transforms the 16 luma block DC values: the 2-D Hadamard
// sum halved, the exact inverse of the decoder's >>3-scaled inverse.
func vp8FTransformWHT(dc *[16]int32, out *[16]int32) {
	var even [16]int32
	for c := 0; c < 4; c++ {
		t0, t1, t2, t3 := vp8FTransformWHT1D(dc[0*4+c], dc[1*4+c], dc[2*4+c], dc[3*4+c])
		even[0*4+c], even[1*4+c], even[2*4+c], even[3*4+c] = t0, t1, t2, t3
	}
	for k := 0; k < 4; k++ {
		t0, t1, t2, t3 := vp8FTransformWHT1D(even[k*4+0], even[k*4+1], even[k*4+2], even[k*4+3])
		out[k*4+0] = (t0 + 1) >> 1
		out[k*4+1] = (t1 + 1) >> 1
		out[k*4+2] = (t2 + 1) >> 1
		out[k*4+3] = (t3 + 1) >> 1
	}
}

// inverseDCT4 is inverseDCT4 from x/image/vp8: it adds the dequantised
// coefficients to the prediction already in the workspace.
func (e *vp8Encoder) inverseDCT4(y, x int, coeff *[16]int32) {
	const (
		c1 = 85627
		c2 = 35468
	)
	var m [4][4]int32
	for i := 0; i < 4; i++ {
		a := coeff[0+i] + coeff[8+i]
		b := coeff[0+i] - coeff[8+i]
		c := (coeff[4+i]*c2)>>16 - (coeff[12+i]*c1)>>16
		d := (coeff[4+i]*c1)>>16 + (coeff[12+i]*c2)>>16
		m[i][0] = a + d
		m[i][1] = b + c
		m[i][2] = b - c
		m[i][3] = a - d
	}
	for j := 0; j < 4; j++ {
		dc := m[0][j] + 4
		a := dc + m[2][j]
		b := dc - m[2][j]
		c := (m[1][j]*c2)>>16 - (m[3][j]*c1)>>16
		d := (m[1][j]*c1)>>16 + (m[3][j]*c2)>>16
		e.ybr[y+j][x+0] = clip8(int32(e.ybr[y+j][x+0]) + (a+d)>>3)
		e.ybr[y+j][x+1] = clip8(int32(e.ybr[y+j][x+1]) + (b+c)>>3)
		e.ybr[y+j][x+2] = clip8(int32(e.ybr[y+j][x+2]) + (b-c)>>3)
		e.ybr[y+j][x+3] = clip8(int32(e.ybr[y+j][x+3]) + (a-d)>>3)
	}
}

// inverseWHT16 spreads the dequantised WHT coefficients over the luma block
// DC values (inverseWHT16 in x/image/vp8).
func (e *vp8Encoder) inverseWHT16(wht *[16]int32, dc *[16]int32) {
	var m [16]int32
	for i := 0; i < 4; i++ {
		a0 := wht[0+i] + wht[12+i]
		a1 := wht[4+i] + wht[8+i]
		a2 := wht[4+i] - wht[8+i]
		a3 := wht[0+i] - wht[12+i]
		m[0+i] = a0 + a1
		m[8+i] = a0 - a1
		m[4+i] = a3 + a2
		m[12+i] = a3 - a2
	}
	for i := 0; i < 4; i++ {
		head := m[0+i*4] + 3
		a0 := head + m[3+i*4]
		a1 := m[1+i*4] + m[2+i*4]
		a2 := m[1+i*4] - m[2+i*4]
		a3 := head - m[3+i*4]
		dc[4*i+0] = (a0 + a1) >> 3
		dc[4*i+1] = (a3 + a2) >> 3
		dc[4*i+2] = (a0 - a1) >> 3
		dc[4*i+3] = (a3 - a2) >> 3
	}
}

// --- quantisation ---

// vp8MaxLevel is the largest magnitude the token coding can express.
const vp8MaxLevel = 2114

// vp8Band returns the coefficient band of a scan position (section 13.3).
func vp8Band(n int) uint8 { return vp8Bands[n] }

// vp8QuantizeLevel maps a transform coefficient to its coded level.
func vp8QuantizeLevel(coeff int32, factor int) int32 {
	if factor <= 0 {
		return 0
	}
	half := int32(factor / 2)
	level := coeff
	if level < 0 {
		level = -level
		level = -(level + half) / int32(factor)
	} else {
		level = (level + half) / int32(factor)
	}
	if level > vp8MaxLevel {
		level = vp8MaxLevel
	}
	if level < -vp8MaxLevel {
		level = -vp8MaxLevel
	}
	return level
}

// --- coefficient tokens (section 13.3) ---

// writeCoeffs codes one 4x4 block of quantised levels in scan order, mirroring
// parseResiduals4 in x/image/vp8 so that every probability is looked up from
// the same table entry the decoder will use. plane selects the token table and
// ctx is the left+above non-zero count. It returns whether the block carried a
// non-zero coefficient, which feeds the neighbour contexts.
//
// skipDC reports that the DC was carried by the WHT plane: the p[0] bit then
// covers the first AC coefficient and the DC level is never coded here.
func (w *vp8BoolWriter) writeCoeffs(plane, ctx int, skipDC bool, levels *[16]int32) uint8 {
	prob := &vp8DefaultTokenProb[plane]
	first := 0
	if skipDC {
		first = 1
	}
	any := false
	for k := first; k < 16; k++ {
		if levels[vp8Zigzag[k]] != 0 {
			any = true
			break
		}
	}
	p := &prob[vp8Band(first)][ctx]
	if !any {
		w.writeBit(0, p[0])
		return 0
	}
	w.writeBit(1, p[0])
	// The decoder advances the scan position before reading the token, so the
	// first magnitude coded here is scan position first+1.
	for n := first; n != 16; {
		n++
		level := levels[vp8Zigzag[n-1]]
		if level == 0 {
			w.writeBit(0, p[1])
			p = &prob[vp8Band(n)][0]
			continue
		}
		w.writeBit(1, p[1])
		value := level
		if value < 0 {
			value = -value
		}
		v := int(value)
		band := &prob[vp8Band(n)]
		if v == 1 {
			w.writeBit(0, p[2])
			p = &band[1]
		} else {
			w.writeBit(1, p[2])
			switch {
			case v == 2:
				w.writeBit(0, p[3])
				w.writeBit(0, p[4])
			case v == 3 || v == 4:
				w.writeBit(0, p[3])
				w.writeBit(1, p[4])
				w.writeBit(v-3, p[5])
			case v == 5 || v == 6:
				w.writeBit(1, p[3])
				w.writeBit(0, p[6])
				w.writeBit(0, p[7])
				w.writeBit(v-5, 159)
			case v >= 7 && v <= 10:
				w.writeBit(1, p[3])
				w.writeBit(0, p[6])
				w.writeBit(1, p[7])
				extra := v - 7
				w.writeBit(extra>>1, 165)
				w.writeBit(extra&1, 145)
			default:
				w.writeBit(1, p[3])
				w.writeBit(1, p[6])
				category := 3
				switch {
				case v < 19:
					category = 0
				case v < 35:
					category = 1
				case v < 67:
					category = 2
				}
				b1 := category >> 1
				b0 := category & 1
				w.writeBit(b1, p[8])
				w.writeBit(b0, p[9+b1])
				table := &vp8Cat3456[category]
				bits := 0
				for table[bits] != 0 {
					bits++
				}
				remainder := uint32(v - (3 + (8 << category)))
				for i := 0; i < bits; i++ {
					w.writeBit(int(remainder>>uint(bits-1-i)&1), table[i])
				}
			}
			p = &band[2]
		}
		if level < 0 {
			w.writeBit(1, 128)
		} else {
			w.writeBit(0, 128)
		}
		if n == 16 {
			return 1
		}
		more := false
		for k := n; k < 16; k++ {
			if levels[vp8Zigzag[k]] != 0 {
				more = true
				break
			}
		}
		if !more {
			w.writeBit(0, p[0])
			return 1
		}
		w.writeBit(1, p[0])
	}
	return 1
}

// --- macroblock coding ---

// vp8Macroblock is one analysed macroblock: the chosen prediction modes, the
// quantised coefficients and the reconstructed samples.
type vp8Macroblock struct {
	useY16  bool
	predY16 uint8
	predC8  uint8
	predY4  [4][4]uint8
	levels  [25][16]int32
	wht     [16]int32
	sad     int
	ybr     [26][32]uint8
}

// decideMacroblock analyses one macroblock and returns the better of the 16x16
// and 4x4 luma coding paths, with the chroma prediction and coefficients
// already filled in.
func (e *vp8Encoder) decideMacroblock(mbx, mby int) vp8Macroblock {
	start := e.ybr
	wide := e.analyseWide(start, mbx, mby)
	chosen := wide
	// A macroblock the 16x16 predictor already matches to within two levels
	// per sample cannot be improved enough by 4x4 prediction to pay for its
	// mode bits, so the search is skipped there (this is the common case on
	// flat and smooth content).
	if wide.sad > 2*256 {
		small := e.analyseSmall(start, mbx, mby)
		if small.sad*100 < wide.sad*85 {
			// 4x4 prediction pays extra mode bits and drops the WHT, so it
			// has to win by a clear margin to be worth it.
			chosen = small
		}
	}
	e.ybr = chosen.ybr
	e.codeChroma(mbx, mby, &chosen)
	return chosen
}

// analyseWide builds the 16x16 luma candidate.
func (e *vp8Encoder) analyseWide(start [26][32]uint8, mbx, mby int) vp8Macroblock {
	result := vp8Macroblock{useY16: true}
	bestMode, bestSad := uint8(vp8PredDC), math.MaxInt32
	for _, mode := range [4]uint8{vp8PredDC, vp8PredTM, vp8PredVE, vp8PredHE} {
		e.ybr = start
		e.predWide(1, 8, 16, e.edgeMode(mbx, mby, mode))
		if sad := e.sadWorkspace(1, 8, 16, 0, mbx, mby); sad < bestSad {
			bestSad, bestMode = sad, mode
		}
	}
	result.predY16 = bestMode
	e.ybr = start
	e.predWide(1, 8, 16, e.edgeMode(mbx, mby, bestMode))

	var dc [16]int32
	var residual, transform [16]int32
	for by := 0; by < 4; by++ {
		for bx := 0; bx < 4; bx++ {
			n := by*4 + bx
			e.gatherResidual(1+by*4, 8+bx*4, 0, mbx, mby, &residual)
			vp8FTransform4x4(&residual, &transform)
			dc[n] = vp8QuantizeLevel(transform[0], e.quant.y1dc)
			result.levels[n][0] = 0
			for k := 1; k < 16; k++ {
				result.levels[n][k] = vp8QuantizeLevel(transform[k], e.quant.y1ac)
			}
		}
	}
	vp8FTransformWHT(&dc, &result.wht)
	result.wht[0] = vp8QuantizeLevel(result.wht[0], e.quant.y2dc)
	for k := 1; k < 16; k++ {
		result.wht[k] = vp8QuantizeLevel(result.wht[k], e.quant.y2ac)
	}
	// Reconstruct exactly as the decoder will.
	var whtDequant [16]int32
	for k := 0; k < 16; k++ {
		factor := e.quant.y2ac
		if k == 0 {
			factor = e.quant.y2dc
		}
		whtDequant[k] = result.wht[k] * int32(factor)
	}
	var dcRecon [16]int32
	e.inverseWHT16(&whtDequant, &dcRecon)
	var coeff [16]int32
	for by := 0; by < 4; by++ {
		for bx := 0; bx < 4; bx++ {
			n := by*4 + bx
			coeff = [16]int32{}
			coeff[0] = dcRecon[n]
			for k := 1; k < 16; k++ {
				coeff[k] = result.levels[n][k] * int32(e.quant.y1ac)
			}
			e.inverseDCT4(1+by*4, 8+bx*4, &coeff)
		}
	}
	result.sad = e.sadWorkspace(1, 8, 16, 0, mbx, mby)
	result.ybr = e.ybr
	return result
}

// analyseSmall builds the 4x4 luma candidate, choosing each sub-block mode by
// SAD against the reconstruction produced by the blocks before it.
func (e *vp8Encoder) analyseSmall(start [26][32]uint8, mbx, mby int) vp8Macroblock {
	result := vp8Macroblock{useY16: false}
	e.ybr = start
	var residual, transform, coeff [16]int32
	for by := 0; by < 4; by++ {
		for bx := 0; bx < 4; bx++ {
			y, x := 1+by*4, 8+bx*4
			bestMode, bestSad := uint8(vp8PredDC), math.MaxInt32
			for mode := uint8(0); mode < 10; mode++ {
				e.pred4(y, x, mode)
				if sad := e.sadWorkspace(y, x, 4, 0, mbx, mby); sad < bestSad {
					bestSad, bestMode = sad, mode
				}
			}
			result.predY4[by][bx] = bestMode
			e.pred4(y, x, bestMode)
			n := by*4 + bx
			e.gatherResidual(y, x, 0, mbx, mby, &residual)
			vp8FTransform4x4(&residual, &transform)
			for k := 0; k < 16; k++ {
				factor := e.quant.y1ac
				if k == 0 {
					factor = e.quant.y1dc
				}
				result.levels[n][k] = vp8QuantizeLevel(transform[k], factor)
				coeff[k] = result.levels[n][k] * int32(factor)
			}
			e.inverseDCT4(y, x, &coeff)
		}
	}
	result.sad = e.sadWorkspace(1, 8, 16, 0, mbx, mby)
	result.ybr = e.ybr
	return result
}

// codeChroma picks the chroma prediction mode and codes both planes.
func (e *vp8Encoder) codeChroma(mbx, mby int, result *vp8Macroblock) {
	start := e.ybr
	bestMode, bestSad := uint8(vp8PredDC), math.MaxInt32
	for _, mode := range [4]uint8{vp8PredDC, vp8PredTM, vp8PredVE, vp8PredHE} {
		e.ybr = start
		chromaMode := e.edgeMode(mbx, mby, mode)
		e.predWide(18, 8, 8, chromaMode)
		e.predWide(18, 24, 8, chromaMode)
		sad := e.sadWorkspace(18, 8, 8, 1, mbx, mby) + e.sadWorkspace(18, 24, 8, 2, mbx, mby)
		if sad < bestSad {
			bestSad, bestMode = sad, mode
		}
	}
	e.predChroma8(e.edgeMode(mbx, mby, bestMode))
	result.predC8 = bestMode
	var residual, transform, coeff [16]int32
	for planeIndex, base := range [2]int{16, 20} {
		x := 8
		if planeIndex == 1 {
			x = 24
		}
		for qy := 0; qy < 2; qy++ {
			for qx := 0; qx < 2; qx++ {
				y := 18 + qy*4
				xx := x + qx*4
				e.gatherResidual(y, xx, planeIndex+1, mbx, mby, &residual)
				vp8FTransform4x4(&residual, &transform)
				n := base + qy*2 + qx
				for k := 0; k < 16; k++ {
					factor := e.quant.uvac
					if k == 0 {
						factor = e.quant.uvdc
					}
					result.levels[n][k] = vp8QuantizeLevel(transform[k], factor)
					coeff[k] = result.levels[n][k] * int32(factor)
				}
				e.inverseDCT4(y, xx, &coeff)
			}
		}
	}
	result.ybr = e.ybr
}

// predChroma8 predicts both chroma planes with one mode.
func (e *vp8Encoder) predChroma8(mode uint8) {
	e.predWide(18, 8, 8, mode)
	e.predWide(18, 24, 8, mode)
}

// sourceRegion resolves the source plane and the top-left sample that the
// block at workspace position (y, x) corresponds to. plane is 0 for luma, 1 for
// Cb, 2 for Cr; the workspace places luma at row 1 and column 8, and chroma at
// row 18 with column 8 (Cb) or 24 (Cr).
func (e *vp8Encoder) sourceRegion(y, x, plane, mbx, mby int) (data []uint8, top, left, stride int) {
	switch plane {
	case 0:
		return e.source.y, 16*mby + (y - 1), 16*mbx + (x - 8), e.source.stride
	case 1:
		return e.source.cb, 8*mby + (y - 18), 8*mbx + (x - 8), e.source.cstride
	default:
		return e.source.cr, 8*mby + (y - 18), 8*mbx + (x - 24), e.source.cstride
	}
}

// gatherResidual fills the 4x4 residual of one block from the workspace
// prediction and the matching source samples.
func (e *vp8Encoder) gatherResidual(y, x, plane, mbx, mby int, out *[16]int32) {
	data, top, left, stride := e.sourceRegion(y, x, plane, mbx, mby)
	for j := 0; j < 4; j++ {
		row := data[(top+j)*stride+left:]
		mirror := e.ybr[y+j][x : x+4]
		for i := 0; i < 4; i++ {
			out[j*4+i] = int32(row[i]) - int32(mirror[i])
		}
	}
}

// sadWorkspace sums absolute differences between the workspace region and the
// source samples.
func (e *vp8Encoder) sadWorkspace(y, x, n, plane, mbx, mby int) int {
	data, top, left, stride := e.sourceRegion(y, x, plane, mbx, mby)
	total := 0
	for j := 0; j < n; j++ {
		row := data[(top+j)*stride+left:]
		mirror := e.ybr[y+j][x : x+n]
		for i := 0; i < n; i++ {
			diff := int(mirror[i]) - int(row[i])
			if diff < 0 {
				diff = -diff
			}
			total += diff
		}
	}
	return total
}

// --- frame assembly ---

// errWebPLossyTooLarge reports that the mode data of a frame cannot fit the
// 19-bit first-partition length field of the VP8 frame tag. The caller falls
// back to the lossless encoder for such frames.
var errWebPLossyTooLarge = errors.New("webp: frame header exceeds the 19-bit partition length")

// vp8FirstPartitionLimit is that field's maximum. It is a variable so the
// fallback path can be exercised without encoding a frame big enough to reach
// the real limit (which needs roughly 26 megapixels of 4x4 mode data).
var vp8FirstPartitionLimit = 1<<19 - 1

// macroblockIsFlat reports whether every coefficient of the macroblock
// quantised to zero, which is exactly what the skip flag tells the decoder.
func macroblockIsFlat(block *vp8Macroblock) bool {
	for n := 0; n < 25; n++ {
		for k := 0; k < 16; k++ {
			if block.levels[n][k] != 0 {
				return false
			}
		}
	}
	for k := 0; k < 16; k++ {
		if block.wht[k] != 0 {
			return false
		}
	}
	return true
}

// encodeWebPLossy encodes a non-premultiplied RGBA raster as a lossy WebP
// file of the given ladder quality.
func encodeWebPLossy(img *image.NRGBA, quality int) ([]byte, error) {
	rect := img.Rect
	width, height := rect.Dx(), rect.Dy()
	if width <= 0 || height <= 0 || width > 1<<14 || height > 1<<14 {
		return nil, errors.New("image encoding requires a 1..16384 pixel extent")
	}
	if quality < 0 {
		quality = 0
	}
	if quality > 100 {
		quality = 100
	}
	planes, alpha, hasAlpha := vp8ConvertToYUV(img)
	encoder := &vp8Encoder{
		width:  width,
		height: height,
		planes: planes,
		source: planes,
		quant:  vp8QuantForBase(vp8BaseQuantFor(quality)),
	}
	encoder.up = make([]vp8Block, encoder.mbw())
	frame, err := encoder.encodeFrame()
	if err != nil {
		return nil, err
	}
	return vp8Container(frame, width, height, alpha, hasAlpha), nil
}

// encodeFrame writes the frame header and both partitions.
func (e *vp8Encoder) encodeFrame() ([]byte, error) {
	e.fp = newVP8BoolWriter(256)
	e.op = newVP8BoolWriter(1024)
	e.useSkip = true
	e.skipProb = e.vp8SkipProbability()
	e.writeCompressedHeader()
	for mby := 0; mby < e.mbh(); mby++ {
		e.left = vp8Block{}
		for mbx := 0; mbx < e.mbw(); mbx++ {
			e.encodeMacroblock(mbx, mby)
		}
	}
	first := e.fp.finish()
	tokens := e.op.finish()
	if len(first) > vp8FirstPartitionLimit {
		return nil, errWebPLossyTooLarge
	}
	header := make([]byte, 10, 10+len(first)+len(tokens))
	tag := uint32(0)      // key frame, version 0
	tag |= uint32(1) << 4 // show frame
	tag |= uint32(len(first)) << 5
	header[0] = byte(tag)
	header[1] = byte(tag >> 8)
	header[2] = byte(tag >> 16)
	header[3] = 0x9d
	header[4] = 0x01
	header[5] = 0x2a
	binary.LittleEndian.PutUint16(header[6:], uint16(e.width))
	binary.LittleEndian.PutUint16(header[8:], uint16(e.height))
	out := append(header, first...)
	return append(out, tokens...), nil
}

// encodeMacroblock writes one macroblock: its mode flags into the first
// partition, its coefficients into the token partition, and the reconstruction
// into the planes.
func (e *vp8Encoder) encodeMacroblock(mbx, mby int) {
	e.prepareWorkspace(mbx, mby)
	block := e.decideMacroblock(mbx, mby)
	flat := macroblockIsFlat(&block)
	if flat {
		e.fp.writeBit(1, e.skipProb)
	} else {
		e.fp.writeBit(0, e.skipProb)
	}
	e.writeLumaMode(mbx, &block)
	e.writeChromaMode(block.predC8)
	if flat {
		e.left.nzMask = 0
		e.up[mbx].nzMask = 0
		e.left.nzY16 = 0
		e.up[mbx].nzY16 = 0
	} else {
		e.writeResiduals(mbx, &block)
	}
	e.copyReconstruction(mbx, mby)
	if block.useY16 {
		for i := 0; i < 4; i++ {
			e.left.pred[i] = block.predY16
			e.up[mbx].pred[i] = block.predY16
		}
	}
}

// writeLumaMode codes the luma prediction mode of one macroblock.
func (e *vp8Encoder) writeLumaMode(mbx int, block *vp8Macroblock) {
	if block.useY16 {
		e.fp.writeBit(1, 145)
		switch block.predY16 {
		case vp8PredDC:
			e.fp.writeBit(0, 156)
			e.fp.writeBit(0, 163)
		case vp8PredVE:
			e.fp.writeBit(0, 156)
			e.fp.writeBit(1, 163)
		case vp8PredHE:
			e.fp.writeBit(1, 156)
			e.fp.writeBit(0, 128)
		default: // TM
			e.fp.writeBit(1, 156)
			e.fp.writeBit(1, 128)
		}
		return
	}
	e.fp.writeBit(0, 145)
	for j := 0; j < 4; j++ {
		p := e.left.pred[j]
		for i := 0; i < 4; i++ {
			mode := block.predY4[j][i]
			prob := &vp8PredProb[e.up[mbx].pred[i]][p]
			writeIntra4Mode(e.fp, mode, prob)
			e.up[mbx].pred[i] = mode
			p = mode
		}
		e.left.pred[j] = p
	}
}

// writeIntra4Mode codes one 4x4 intra mode against its neighbour probabilities.
func writeIntra4Mode(w *vp8BoolWriter, mode uint8, prob *[9]uint8) {
	switch mode {
	case vp8PredDC:
		w.writeBit(0, prob[0])
	case vp8PredTM:
		w.writeBit(1, prob[0])
		w.writeBit(0, prob[1])
	case vp8PredVE:
		w.writeBit(1, prob[0])
		w.writeBit(1, prob[1])
		w.writeBit(0, prob[2])
	case vp8PredHE:
		w.writeBit(1, prob[0])
		w.writeBit(1, prob[1])
		w.writeBit(1, prob[2])
		w.writeBit(0, prob[3])
		w.writeBit(0, prob[4])
	case vp8PredRD:
		w.writeBit(1, prob[0])
		w.writeBit(1, prob[1])
		w.writeBit(1, prob[2])
		w.writeBit(0, prob[3])
		w.writeBit(1, prob[4])
		w.writeBit(0, prob[5])
	case vp8PredVR:
		w.writeBit(1, prob[0])
		w.writeBit(1, prob[1])
		w.writeBit(1, prob[2])
		w.writeBit(0, prob[3])
		w.writeBit(1, prob[4])
		w.writeBit(1, prob[5])
	case vp8PredLD:
		w.writeBit(1, prob[0])
		w.writeBit(1, prob[1])
		w.writeBit(1, prob[2])
		w.writeBit(1, prob[3])
		w.writeBit(0, prob[6])
	case vp8PredVL:
		w.writeBit(1, prob[0])
		w.writeBit(1, prob[1])
		w.writeBit(1, prob[2])
		w.writeBit(1, prob[3])
		w.writeBit(1, prob[6])
		w.writeBit(0, prob[7])
	case vp8PredHD:
		w.writeBit(1, prob[0])
		w.writeBit(1, prob[1])
		w.writeBit(1, prob[2])
		w.writeBit(1, prob[3])
		w.writeBit(1, prob[6])
		w.writeBit(1, prob[7])
		w.writeBit(0, prob[8])
	default: // HU
		w.writeBit(1, prob[0])
		w.writeBit(1, prob[1])
		w.writeBit(1, prob[2])
		w.writeBit(1, prob[3])
		w.writeBit(1, prob[6])
		w.writeBit(1, prob[7])
		w.writeBit(1, prob[8])
	}
}

// writeChromaMode codes the 8x8 chroma prediction mode.
func (e *vp8Encoder) writeChromaMode(mode uint8) {
	switch mode {
	case vp8PredDC:
		e.fp.writeBit(0, 142)
	case vp8PredVE:
		e.fp.writeBit(1, 142)
		e.fp.writeBit(0, 114)
	case vp8PredHE:
		e.fp.writeBit(1, 142)
		e.fp.writeBit(1, 114)
		e.fp.writeBit(0, 183)
	default: // TM
		e.fp.writeBit(1, 142)
		e.fp.writeBit(1, 114)
		e.fp.writeBit(1, 183)
	}
}

// writeResiduals codes the coefficients of one macroblock and updates the
// neighbour entropy contexts exactly as the decoder does.
func (e *vp8Encoder) writeResiduals(mbx int, block *vp8Macroblock) {
	plane := 3 // planeY1SansY2
	if block.useY16 {
		plane = 0 // planeY1WithY2
		ctx := int(e.left.nzY16 + e.up[mbx].nzY16)
		wht := block.wht
		nz := e.op.writeCoeffs(1, ctx, false, &wht)
		e.left.nzY16 = nz
		e.up[mbx].nzY16 = nz
	}
	var leftNz, upNz [4]uint8
	for i := 0; i < 4; i++ {
		leftNz[i] = e.left.nzMask >> uint(i) & 1
		upNz[i] = e.up[mbx].nzMask >> uint(i) & 1
	}
	var leftMask, upMask uint8
	for y := 0; y < 4; y++ {
		nz := leftNz[y]
		for x := 0; x < 4; x++ {
			levels := block.levels[y*4+x]
			nz = e.op.writeCoeffs(plane, int(nz+upNz[x]), block.useY16, &levels)
			upNz[x] = nz
		}
		leftNz[y] = nz
		leftMask |= nz << uint(y)
	}
	for i := 0; i < 4; i++ {
		upMask |= upNz[i] << uint(i)
	}
	// Chroma: two 2x2 quadrants per plane, the Cb quadrants taking bits 4-5 and
	// the Cr quadrants bits 6-7 of the neighbour masks.
	for i := 0; i < 4; i++ {
		leftNz[i] = e.left.nzMask >> uint(4+i) & 1
		upNz[i] = e.up[mbx].nzMask >> uint(4+i) & 1
	}
	for c := 0; c < 4; c += 2 {
		base := 16
		if c == 2 {
			base = 20
		}
		for y := 0; y < 2; y++ {
			nz := leftNz[y+c]
			for x := 0; x < 2; x++ {
				levels := block.levels[base+y*2+x]
				nz = e.op.writeCoeffs(2, int(nz+upNz[x+c]), false, &levels)
				upNz[x+c] = nz
			}
			leftNz[y+c] = nz
			leftMask |= nz << uint(4+y+c)
		}
	}
	for i := 0; i < 4; i++ {
		upMask |= upNz[i] << uint(4+i)
	}
	e.left.nzMask = leftMask
	e.up[mbx].nzMask = upMask
}

// writeCompressedHeader writes everything that precedes the macroblock data in
// the first partition.
func (e *vp8Encoder) writeCompressedHeader() {
	w := e.fp
	w.writeBit(0, 128)     // colour space (only 0 is defined)
	w.writeBit(0, 128)     // pixel clamping type
	w.writeBit(0, 128)     // no segmentation
	w.writeBit(0, 128)     // loop filter shape: normal
	w.writeUint(128, 6, 0) // loop filter level 0: no filtering
	w.writeUint(128, 3, 0) // sharpness
	w.writeBit(0, 128)     // no per-reference filter deltas
	w.writeUint(128, 2, 0) // one token partition
	w.writeUint(128, 7, uint32(e.baseQuant()))
	w.writeOptionalInt(vp8LumaDCDelta, 4)
	w.writeOptionalInt(vp8WHTDCDelta, 4)
	w.writeOptionalInt(vp8WHTACDelta, 4)
	w.writeOptionalInt(vp8ChromaDCDelta, 4)
	w.writeOptionalInt(vp8ChromaACDelta, 4)
	w.writeBit(0, 128) // refresh the last frame buffer (still images)
	for plane := 0; plane < 4; plane++ {
		for band := 0; band < 8; band++ {
			for ctx := 0; ctx < 3; ctx++ {
				for i := 0; i < 11; i++ {
					w.writeBit(0, vp8TokenUpdateProb[plane][band][ctx][i])
				}
			}
		}
	}
	w.writeBit(1, 128)
	w.writeUint(128, 8, uint32(e.skipProb))
}

// baseQuant recovers the base quantiser index from the resolved factors so the
// header always describes the factors the encoder actually used.
func (e *vp8Encoder) baseQuant() int {
	for q := 0; q <= 127; q++ {
		if vp8QuantForBase(q) == e.quant {
			return q
		}
	}
	return 0
}

// vp8SkipProbability estimates the fraction of macroblocks whose coefficients
// all quantise to zero, by analysing a bounded sample of the frame; the skip
// flag probability has to be known before the first macroblock is written.
func (e *vp8Encoder) vp8SkipProbability() uint8 {
	const maxSamples = 96
	total := e.mbw() * e.mbh()
	step := 1
	if total > maxSamples {
		step = total / maxSamples
	}
	skipped, sampled := 0, 0
	saved := e.ybr
	savedLeft := e.left
	savedUp := e.up
	// Every sample is analysed against the source planes, which are still
	// untouched at this point, as if its neighbours were already reconstructed.
	e.up = make([]vp8Block, e.mbw())
	for index := 0; index < total && sampled < maxSamples; index += step {
		mbx, mby := index%e.mbw(), index/e.mbw()
		e.left = vp8Block{}
		for i := range e.up {
			e.up[i] = vp8Block{}
		}
		e.prepareWorkspace(mbx, mby)
		block := e.decideMacroblock(mbx, mby)
		if macroblockIsFlat(&block) {
			skipped++
		}
		sampled++
	}
	e.ybr = saved
	e.left = savedLeft
	e.up = savedUp
	if sampled == 0 {
		return 128
	}
	fraction := float64(skipped) / float64(sampled)
	if fraction > 0.9 {
		fraction = 0.9
	}
	return uint8(clip(int(math.Round(255*(1-fraction))), 1, 255))
}

// --- container ---

// vp8Container wraps a VP8 frame in the WebP RIFF container. A source with
// alpha gets a VP8X header and an ALPH chunk, which is how libwebp stores the
// alpha plane; the plan carries no animation, metadata or ICC chunk.
func vp8Container(frame []byte, width, height int, alpha []uint8, hasAlpha bool) []byte {
	chunks := make([][]byte, 0, 3)
	if hasAlpha {
		flags := make([]byte, 10)
		flags[0] = 0x10 // alpha
		flags[4] = byte(width - 1)
		flags[5] = byte((width - 1) >> 8)
		flags[6] = byte((width - 1) >> 16)
		flags[7] = byte(height - 1)
		flags[8] = byte((height - 1) >> 8)
		flags[9] = byte((height - 1) >> 16)
		chunks = append(chunks, webpChunk("VP8X", flags))
		chunks = append(chunks, webpChunk("ALPH", vp8AlphaChunk(alpha, width, height)))
	}
	chunks = append(chunks, webpChunk("VP8 ", frame))
	body := 4 // "WEBP"
	for _, chunk := range chunks {
		body += len(chunk)
	}
	out := make([]byte, 0, body+8)
	out = append(out, "RIFF"...)
	var size [4]byte
	binary.LittleEndian.PutUint32(size[:], uint32(body))
	out = append(out, size[:]...)
	out = append(out, "WEBP"...)
	for _, chunk := range chunks {
		out = append(out, chunk...)
	}
	return out
}

// webpChunk assembles one RIFF chunk with its even-byte padding.
func webpChunk(fourCC string, data []byte) []byte {
	out := make([]byte, 0, len(data)+9)
	out = append(out, fourCC...)
	var size [4]byte
	binary.LittleEndian.PutUint32(size[:], uint32(len(data)))
	out = append(out, size[:]...)
	out = append(out, data...)
	if len(data)%2 != 0 {
		out = append(out, 0)
	}
	return out
}

// vp8AlphaChunk builds the ALPH payload: a header byte selecting the lossless
// VP8L compression of the alpha plane with no filtering, then the plane's
// VP8L stream (webp_encode.go) without its five-byte image header, which the
// decoder synthesises from the canvas size.
func vp8AlphaChunk(alpha []uint8, width, height int) []byte {
	plane := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			a := alpha[y*width+x]
			offset := plane.PixOffset(x, y)
			plane.Pix[offset+0] = a
			plane.Pix[offset+1] = a
			plane.Pix[offset+2] = a
			plane.Pix[offset+3] = a
		}
	}
	stream, err := vp8lImagePayload(plane, false)
	if err != nil {
		// A plane that the lossless writer rejects (dimensions out of range)
		// falls back to uncompressed alpha, which every WebP decoder accepts.
		out := make([]byte, 1, 1+len(alpha))
		out[0] = 0x00
		return append(out, alpha...)
	}
	out := make([]byte, 0, len(stream)+1)
	out = append(out, 0x01)
	return append(out, stream...)
}

// --- colour conversion ---

// vp8ConvertToYUV converts the raster to studio-range 4:2:0 planes with the
// coefficients libwebp uses (YUV_FIX 16), so a decoder reconstructs the colours
// libwebp would. Edge padding replicates the last row and column.
func vp8ConvertToYUV(img *image.NRGBA) (*vp8Planes, []uint8, bool) {
	width, height := img.Rect.Dx(), img.Rect.Dy()
	planes := newVP8Planes(width, height)
	hasAlpha := false
	var alpha []uint8
	if !img.Opaque() {
		alpha = make([]uint8, width*height)
		for y := 0; y < height; y++ {
			for x := 0; x < width; x++ {
				a := img.Pix[img.PixOffset(img.Rect.Min.X+x, img.Rect.Min.Y+y)+3]
				alpha[y*width+x] = a
				if a != 0xff {
					hasAlpha = true
				}
			}
		}
		if !hasAlpha {
			alpha = nil
		}
	}
	pixel := func(x, y int) (int, int, int) {
		if x >= width {
			x = width - 1
		}
		if y >= height {
			y = height - 1
		}
		offset := img.PixOffset(img.Rect.Min.X+x, img.Rect.Min.Y+y)
		return int(img.Pix[offset]), int(img.Pix[offset+1]), int(img.Pix[offset+2])
	}
	for y := 0; y < planes.mbh*16; y++ {
		for x := 0; x < planes.mbw*16; x++ {
			r, g, b := pixel(x, y)
			planes.y[y*planes.stride+x] = vp8RGBToY(r, g, b)
		}
	}
	for y := 0; y < planes.mbh*8; y++ {
		for x := 0; x < planes.mbw*8; x++ {
			var sumR, sumG, sumB int
			for dy := 0; dy < 2; dy++ {
				for dx := 0; dx < 2; dx++ {
					r, g, b := pixel(2*x+dx, 2*y+dy)
					sumR += r
					sumG += g
					sumB += b
				}
			}
			r, g, b := sumR/4, sumG/4, sumB/4
			planes.cb[y*planes.cstride+x] = vp8RGBToU(r, g, b)
			planes.cr[y*planes.cstride+x] = vp8RGBToV(r, g, b)
		}
	}
	return planes, alpha, hasAlpha
}

// vp8RGBToY is libwebp's studio-range luma conversion.
func vp8RGBToY(r, g, b int) uint8 {
	luma := 16839*r + 33059*g + 6420*b
	return uint8(clip((luma+(1<<15)+(16<<16))>>16, 0, 255))
}

// vp8RGBToU is libwebp's studio-range blue-difference conversion.
func vp8RGBToU(r, g, b int) uint8 {
	uv := -9719*r - 19081*g + 28800*b
	return uint8(clip((uv+(1<<15)+(128<<16))>>16, 0, 255))
}

// vp8RGBToV is libwebp's studio-range red-difference conversion.
func vp8RGBToV(r, g, b int) uint8 {
	uv := 28800*r - 24116*g - 4684*b
	return uint8(clip((uv+(1<<15)+(128<<16))>>16, 0, 255))
}
