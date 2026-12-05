// Port of DSH packages/llm/llm-deepseek/src/request-pricing.ts.
//
// Provider-side request-image pricing for DeepSeek routes: prices every
// retained surface occurrence at its per-model request target with the
// published vision-token accounting, and every occurrence the surface marks
// offloaded as its placeholder text.

package llmdeepseek

import (
	"math"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

const (
	// DefaultMaxRequestFilesBytes bounds accumulated file-referenced image bytes per request.
	DefaultMaxRequestFilesBytes = 128 * 1024 * 1024
	// DefaultMaxImagesPerRequest is the provider request image-count limit.
	DefaultMaxImagesPerRequest = 600
	// DefaultLowDetailImagePixelBudget is the total-pixel budget matching provider low-detail image input.
	DefaultLowDetailImagePixelBudget = 512 * 512
	// DefaultRequestImageTargetBytes is the encoded-byte target for one deterministic model-request image.
	DefaultRequestImageTargetBytes = 2 * 1024 * 1024
	// RequestImageMaxDimension is the provider per-side limit applied to every request image.
	RequestImageMaxDimension = 4096
)

// ResolveRequestImageTargetBytes resolves the encoded-byte target one model
// route applies to every request image.
func ResolveRequestImageTargetBytes(model DeepSeekCatalogModel) float64 {
	if model.ImageTargetBytes != nil {
		return *model.ImageTargetBytes
	}
	return DefaultRequestImageTargetBytes
}

// ResolveRequestImageTarget resolves maximum request dimensions from the
// published token grid or the model's pixel budget, capped by the provider
// per-side limit. Small images are never enlarged.
func ResolveRequestImageTarget(model DeepSeekCatalogModel, width, height int) llm.ImageRequestTarget {
	var projected attachment.Dimensions
	switch {
	case model.ImagePixelBudget == nil:
		projected = DeepSeekRequestImageDimensions(width, height)
	case model.ImagePixelBudget.Low:
		projected = attachment.RequestImageDimensions(width, height, DefaultLowDetailImagePixelBudget, math.Inf(1), math.Inf(1))
	default:
		projected = attachment.RequestImageDimensions(width, height, model.ImagePixelBudget.Pixels, math.Inf(1), math.Inf(1))
	}
	if max(projected.Width, projected.Height) > RequestImageMaxDimension {
		projected = attachment.LongEdgeDimensions(width, height, RequestImageMaxDimension)
	}
	return llm.ImageRequestTarget{
		Width: projected.Width, Height: projected.Height,
		MaxImageBytes: MaxImageBytes, ImageTargetBytes: int(ResolveRequestImageTargetBytes(model)),
	}
}

type imagePricing struct {
	price func(images []llm.ContentBlock) []llm.LlmImageRequestPrice
}

func (p imagePricing) PriceImages(images []llm.ContentBlock) []llm.LlmImageRequestPrice {
	return p.price(images)
}

// DeepSeekImageRequestPricing builds the request-image pricing for one route
// from a validated connection snapshot. Uncatalogued and text-only models
// price every occurrence as its deterministic text substitution;
// image-capable models price an offloaded occurrence as its placeholder text
// and a retained one by its projected request dimensions.
func DeepSeekImageRequestPricing(connection *DeepSeekConnectionOptions, model string, resolveAccess llm.ImageAttachmentAccessResolver) llm.LlmImageRequestPricing {
	catalogModel := connection.model(model)
	access := func(ref llm.ImageAttachmentRef) *llm.ImageAttachmentAccess {
		if resolveAccess == nil {
			return nil
		}
		return resolveAccess(ref)
	}
	if catalogModel == nil || !hasModality(catalogModel.InputModalities, llm.ModalityImage) {
		return imagePricing{price: func(images []llm.ContentBlock) []llm.LlmImageRequestPrice {
			out := make([]llm.LlmImageRequestPrice, 0, len(images))
			for _, image := range images {
				out = append(out, llm.LlmImageRequestPrice{VisualTokens: 0, Text: llm.TextOnlyImageText(*image.Image)})
			}
			return out
		}}
	}
	entry := catalogModel.Clone()
	return imagePricing{price: func(images []llm.ContentBlock) []llm.LlmImageRequestPrice {
		out := make([]llm.LlmImageRequestPrice, 0, len(images))
		for _, image := range images {
			ref := *image.Image
			if image.Offloaded {
				out = append(out, llm.LlmImageRequestPrice{VisualTokens: 0, Text: llm.OffloadedImageText(ref, access(ref))})
				continue
			}
			target := ResolveRequestImageTarget(entry, ref.Width, ref.Height)
			out = append(out, llm.LlmImageRequestPrice{
				VisualTokens: DeepSeekImageTokens(target.Width, target.Height),
				Text:         llm.RequestImageHandleText(ref, target.Width, target.Height, access(ref)),
			})
		}
		return out
	}}
}

func hasModality(modalities []llm.ModelModality, modality llm.ModelModality) bool {
	for _, candidate := range modalities {
		if candidate == modality {
			return true
		}
	}
	return false
}
