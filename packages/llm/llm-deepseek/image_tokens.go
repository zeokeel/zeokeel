// Port of DSH packages/llm/llm-deepseek/src/image-tokens.ts.
//
// DeepSeek vision-token accounting: the provider's published image-token
// calculator ported verbatim in its current `v41` configuration. The provider
// scales an image below 544×544 total pixels up, aligns it to a 14px-patch
// grid, downsamples 3:1 per axis into token cells, and caps one image at 1024
// tokens by solving the largest aspect-preserving grid inside that budget.

package llmdeepseek

import (
	"fmt"
	"math"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
)

const (
	patchSize       = 14
	downsampleRatio = 3
	maxImageTokens  = 1024
	minPixels       = 544 * 544
	cellSize        = patchSize * downsampleRatio
)

func intDiv(value, divisor float64) float64 { return math.Floor(value / divisor) }
func ceilDivF(value, divisor float64) float64 {
	return math.Floor((value + divisor - 1) / divisor)
}

type gridResize struct {
	gridHeight, gridWidth, bestHeight, bestWidth, numTokens float64
}

func gridTokens(gridHeight, gridWidth float64) float64 { return gridHeight*(gridWidth+1) + 2 }

func gridCells(paddedLength float64) float64 {
	return ceilDivF(intDiv(paddedLength, patchSize), downsampleRatio)
}

func solveResizeRatio(height, width, budget float64) gridResize {
	aspect := height / width
	idealGridWidth := math.Sqrt((budget-2)/aspect+0.25) - 0.5
	idealGridHeight := idealGridWidth * aspect
	var bestHeight, bestWidth float64
	switch {
	case idealGridWidth < 1:
		solvedGridWidth := 1.0
		solvedGridHeight := intDiv(budget-2, solvedGridWidth+1)
		bestWidth = solvedGridWidth * cellSize
		bestHeight = solvedGridHeight * cellSize
	case idealGridHeight < 1:
		solvedGridHeight := 1.0
		solvedGridWidth := intDiv(budget-2, solvedGridHeight) - 1
		bestWidth = solvedGridWidth * cellSize
		bestHeight = solvedGridHeight * cellSize
	default:
		solvedGridWidth := math.Trunc(idealGridWidth)
		solvedGridHeight := math.Trunc(idealGridHeight)
		scale := math.Min(solvedGridWidth*cellSize/width, solvedGridHeight*cellSize/height)
		bestWidth = math.Trunc(width*scale/patchSize) * patchSize
		bestHeight = math.Trunc(height*scale/patchSize) * patchSize
	}
	gridHeight := gridCells(bestHeight)
	gridWidth := gridCells(bestWidth)
	return gridResize{gridHeight, gridWidth, bestHeight, bestWidth, gridTokens(gridHeight, gridWidth)}
}

func safeResize(height, width, paddedHeight, paddedWidth float64) gridResize {
	gridHeight := gridCells(paddedHeight)
	gridWidth := gridCells(paddedWidth)
	direct := gridResize{gridHeight, gridWidth, paddedHeight, paddedWidth, gridTokens(gridHeight, gridWidth)}
	if direct.numTokens <= maxImageTokens {
		return direct
	}
	solved := solveResizeRatio(height, width, maxImageTokens)
	if solved.numTokens > maxImageTokens {
		panic(fmt.Errorf("deepseek image tokens: no grid fits the token budget for %vx%v", width, height))
	}
	return solved
}

func resizeOnce(width, height float64) gridResize {
	scaledWidth, scaledHeight := width, height
	pixels := scaledWidth * scaledHeight
	if pixels < minPixels && pixels > 0 {
		scale := math.Sqrt(minPixels / pixels)
		scaledWidth = math.Trunc(scaledWidth * scale)
		scaledHeight = math.Trunc(scaledHeight * scale)
	}
	paddedWidth := ceilDivF(scaledWidth, patchSize) * patchSize
	paddedHeight := ceilDivF(scaledHeight, patchSize) * patchSize
	return safeResize(scaledHeight, scaledWidth, paddedHeight, paddedWidth)
}

// DeepSeekRequestImageDimensions returns the dimensions the harness sends so
// the provider keeps the whole image: the source itself when its
// patch-padded grid fits the token cap, otherwise the source aspect ratio at
// the solved grid's long edge. Small images are never enlarged.
func DeepSeekRequestImageDimensions(width, height int) attachment.Dimensions {
	w, h := float64(width), float64(height)
	paddedWidth := ceilDivF(w, patchSize) * patchSize
	paddedHeight := ceilDivF(h, patchSize) * patchSize
	if gridTokens(gridCells(paddedHeight), gridCells(paddedWidth)) <= maxImageTokens {
		return attachment.Dimensions{Width: width, Height: height}
	}
	solved := solveResizeRatio(h, w, maxImageTokens)
	longEdge := solved.bestHeight
	if width >= height {
		longEdge = solved.bestWidth
	}
	return attachment.LongEdgeDimensions(width, height, int(longEdge))
}

// DeepSeekImageTokens returns the vision tokens DeepSeek charges for one
// request image of the given dimensions, at most 1024.
func DeepSeekImageTokens(width, height int) int {
	result := resizeOnce(float64(width), float64(height))
	for iteration := 1; iteration < 10; iteration++ {
		next := resizeOnce(result.bestWidth, result.bestHeight)
		if next == result {
			return int(result.numTokens)
		}
		result = next
	}
	panic(fmt.Errorf("deepseek image tokens: resize did not converge for %dx%d", width, height))
}
