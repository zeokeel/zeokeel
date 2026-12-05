// Port of DSH packages/attachment/attachment/src/request-projection.ts.
//
// Pure request-projection geometry shared by model routes and provider-side
// request pricing.

package attachment

import "math"

// RequestImageDimensions computes aspect-preserving integer dimensions
// within total-pixel, width, and height limits (pass +Inf for no width or
// height limit); small images are not enlarged.
func RequestImageDimensions(width, height int, maxPixels, maxWidth, maxHeight float64) Dimensions {
	w, h := float64(width), float64(height)
	scale := math.Min(math.Min(1, math.Sqrt(maxPixels/(w*h))), math.Min(maxWidth/w, maxHeight/h))
	if scale == 1 {
		return Dimensions{width, height}
	}
	round := func(x float64) float64 { return math.Floor(x + 0.5) } // JS Math.round
	if width >= height {
		projectedWidth := math.Max(1, math.Floor(w*scale))
		projectedHeight := math.Max(1, round(projectedWidth*h/w))
		for projectedWidth*projectedHeight > maxPixels && projectedWidth > 1 {
			projectedWidth--
			projectedHeight = math.Max(1, round(projectedWidth*h/w))
		}
		return Dimensions{int(projectedWidth), int(projectedHeight)}
	}
	projectedHeight := math.Max(1, math.Floor(h*scale))
	projectedWidth := math.Max(1, round(projectedHeight*w/h))
	for projectedWidth*projectedHeight > maxPixels && projectedHeight > 1 {
		projectedHeight--
		projectedWidth = math.Max(1, round(projectedHeight*w/h))
	}
	return Dimensions{int(projectedWidth), int(projectedHeight)}
}

// LongEdgeDimensions computes aspect-preserving integer dimensions with an
// exact long edge; a long edge at or above the source returns the source.
func LongEdgeDimensions(width, height, longEdge int) Dimensions {
	if longEdge >= max(width, height) {
		return Dimensions{width, height}
	}
	round := func(x float64) int { return int(math.Floor(x + 0.5)) }
	if width >= height {
		return Dimensions{longEdge, max(1, round(float64(longEdge)*float64(height)/float64(width)))}
	}
	return Dimensions{max(1, round(float64(longEdge)*float64(width)/float64(height))), longEdge}
}
