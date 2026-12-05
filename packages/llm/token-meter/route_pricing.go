// Port of DSH packages/llm/token-meter/src/route-pricing.ts.
//
// Request-projected surface pricing: replaces attachment-block heuristics with
// the image and file representations sent to the routed model.

package tokenmeter

import (
	"fmt"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// PricedSurface is one surface priced for a request route: public nodes plus
// their total.
type PricedSurface struct {
	// Nodes are positional nodes carrying both the route price and the
	// fixed-heuristic price.
	Nodes []TokenSurfaceNode
	// SurfaceTokens is the sum of the route prices across the surface.
	SurfaceTokens int
}

// PriceSurface prices one ordered surface under its model-request attachment
// projection. pricing nil keeps the fixed heuristic; fileText nil keeps the
// fixed file price. An error reports DSH's message when the pricing answers a
// different occurrence count than it was asked.
func PriceSurface(
	nodes []MeterSurfaceNode,
	pricing llm.LlmImageRequestPricing,
	fileText func(llm.FileAttachmentRef) string,
) (PricedSurface, error) {
	var images []llm.ContentBlock
	if pricing != nil {
		for _, node := range nodes {
			images = append(images, node.Images...)
		}
	}
	hasFiles := false
	if fileText != nil {
		for _, node := range nodes {
			if len(node.Files) > 0 {
				hasFiles = true
				break
			}
		}
	}
	if (pricing == nil || len(images) == 0) && !hasFiles {
		publicNodes := make([]TokenSurfaceNode, 0, len(nodes))
		surfaceTokens := 0
		for _, node := range nodes {
			surfaceTokens += node.HeuristicTokens
			publicNodes = append(publicNodes, TokenSurfaceNode{
				Seq: node.Seq, Tokens: node.HeuristicTokens, HeuristicTokens: node.HeuristicTokens,
			})
		}
		return PricedSurface{Nodes: publicNodes, SurfaceTokens: surfaceTokens}, nil
	}
	var prices []llm.LlmImageRequestPrice
	if pricing != nil {
		prices = pricing.PriceImages(images)
		if len(prices) != len(images) {
			return PricedSurface{}, fmt.Errorf(
				"token meter: route image pricing answered %d prices for %d occurrences", len(prices), len(images),
			)
		}
	}
	cursor := 0
	surfaceTokens := 0
	publicNodes := make([]TokenSurfaceNode, 0, len(nodes))
	for _, node := range nodes {
		tokens := node.HeuristicTokens
		if fileText != nil && len(node.Files) > 0 {
			tokens -= node.FileStructuralTokens
			for _, file := range node.Files {
				tokens += EstimateContent([]llm.ContentBlock{llm.TextBlock(fileText(file))})
			}
		}
		if pricing != nil && len(node.Images) > 0 {
			tokens -= node.ImageStructuralTokens
			for range node.Images {
				price := prices[cursor]
				cursor++
				tokens += price.VisualTokens + EstimateContent([]llm.ContentBlock{llm.TextBlock(price.Text)})
			}
		}
		surfaceTokens += tokens
		publicNodes = append(publicNodes, TokenSurfaceNode{
			Seq: node.Seq, Tokens: tokens, HeuristicTokens: node.HeuristicTokens,
		})
	}
	return PricedSurface{Nodes: publicNodes, SurfaceTokens: surfaceTokens}, nil
}
