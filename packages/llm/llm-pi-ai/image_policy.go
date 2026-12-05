// Port of DSH packages/llm/llm-pi-ai/src/image-policy.ts.

package llmpiai

import (
	"math"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// piImageRequestBudget is context.ts PiImageRequestBudget.
type piImageRequestBudget struct {
	maxPixels     int
	maxImageBytes int
	maxWidth      *int
	maxHeight     *int
}

// resolveImageRequestBudget is image-policy.ts resolveImageRequestBudget.
func resolveImageRequestBudget(model *piModel, profile *resolvedProfile) (piImageRequestBudget, error) {
	var maxWidth, maxHeight, catalogBytes *int
	if model.InputLimits != nil && model.InputLimits.Images != nil && model.InputLimits.Images.Resize != nil {
		resize := model.InputLimits.Images.Resize
		if resize.MaxWidth != nil {
			maxWidth = intPtr(int(*resize.MaxWidth))
		}
		if resize.MaxHeight != nil {
			maxHeight = intPtr(int(*resize.MaxHeight))
		}
		if resize.MaxBytes != nil {
			catalogBytes = intPtr(int(math.Floor(*resize.MaxBytes/4)) * 3)
		}
	}
	if profile.requestImageMaxDimension != nil {
		maxWidth, maxHeight = profile.requestImageMaxDimension, profile.requestImageMaxDimension
	}
	allocated := profile.maxRequestImageBytes / profile.requestImageBudgetCount / 4 * 3
	limit := defaultRequestImageMaxBytes
	if profile.maxImageBytes != nil {
		limit = *profile.maxImageBytes
	} else if catalogBytes != nil {
		limit = *catalogBytes
	}
	maxImageBytes := min(allocated, limit)
	if maxImageBytes < 1 {
		return piImageRequestBudget{}, llm.NewLlmError("pi-ai image byte budget cannot encode a nonempty base64 image; increase the image byte limits.", "INVALID_CONFIG", nil)
	}
	return piImageRequestBudget{maxPixels: profile.requestImagePixelBudget, maxImageBytes: maxImageBytes, maxWidth: maxWidth, maxHeight: maxHeight}, nil
}
