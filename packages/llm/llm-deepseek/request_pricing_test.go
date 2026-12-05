// Port of DSH packages/llm/llm-deepseek/tests/request-pricing.spec.ts.

package llmdeepseek

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// pricingRef builds the spec's `ref(name, width, height, bytes)` fixture: the
// attachment id is `sha256:` + name padded to eight characters with '0'.
func pricingRef(name string, width, height int, bytes ...int) llm.ImageAttachmentRef {
	size := 1024
	if len(bytes) > 0 {
		size = bytes[0]
	}
	padded := name
	for len(padded) < 8 {
		padded += "0"
	}
	label := name
	return llm.ImageAttachmentRef{
		AttachmentID: llm.AttachmentID("sha256:" + padded), MediaType: llm.ImagePNG,
		Bytes: size, Width: width, Height: height, Name: &label,
	}
}

func pricingBlock(ref llm.ImageAttachmentRef, offloaded ...bool) llm.ContentBlock {
	block := llm.ImageBlock(ref)
	if len(offloaded) > 0 {
		block.Offloaded = offloaded[0]
	}
	return block
}

func visionConnection(t *testing.T, config Options) *DeepSeekConnectionOptions {
	t.Helper()
	values := Options{"models": []any{
		map[string]any{"id": "vision", "inputModalities": []any{"text", "image"}},
	}}
	for key, value := range config {
		values[key] = value
	}
	connection, err := ResolveAdapterOptions(values, nil)
	if err != nil {
		t.Fatal(err)
	}
	return connection
}

func priceImages(connection *DeepSeekConnectionOptions, model string, access llm.ImageAttachmentAccessResolver, images ...llm.ContentBlock) []llm.LlmImageRequestPrice {
	pricing := DeepSeekImageRequestPricing(connection, model, access)
	if pricing == nil {
		return nil
	}
	return pricing.PriceImages(images)
}

func wantPrices(t *testing.T, got []llm.LlmImageRequestPrice, want []llm.LlmImageRequestPrice) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("price %d: got %+v want %+v", i, got[i], want[i])
		}
	}
}

func TestPricesAnUncataloguedModelAsItsTextOnlySubstitution(t *testing.T) {
	image := pricingRef("photo", 1920, 1080)
	wantPrices(t, priceImages(visionConnection(t, nil), "unlisted", nil, pricingBlock(image)),
		[]llm.LlmImageRequestPrice{{VisualTokens: 0, Text: llm.TextOnlyImageText(image)}})
}

func TestPricesACataloguedTextOnlyModelAsItsTextOnlySubstitution(t *testing.T) {
	image := pricingRef("photo", 1920, 1080)
	connection := mustConnection(t, Options{"models": []any{map[string]any{"id": "text-only"}}})
	wantPrices(t, priceImages(connection, "text-only", nil, pricingBlock(image)),
		[]llm.LlmImageRequestPrice{{VisualTokens: 0, Text: llm.TextOnlyImageText(image)}})
}

func TestPricesARetainedImageByItsProjectedDimensionsPlusHandleText(t *testing.T) {
	image := pricingRef("photo", 1920, 1080)
	wantPrices(t, priceImages(visionConnection(t, nil), "vision", nil, pricingBlock(image)),
		[]llm.LlmImageRequestPrice{{
			VisualTokens: 968,
			Text:         llm.RequestImageHandleText(image, 1708, 961, nil),
		}})
}

func TestPricesAtPerSideCappedRequestDimensions(t *testing.T) {
	for _, c := range []struct {
		width, height, cappedWidth, cappedHeight, tokens int
	}{{8192, 1, 4096, 1, 832}, {1, 8192, 1, 4096, 1024}} {
		image := pricingRef("thin", c.width, c.height)
		wantPrices(t, priceImages(visionConnection(t, nil), "vision", nil, pricingBlock(image)),
			[]llm.LlmImageRequestPrice{{
				VisualTokens: c.tokens,
				Text:         llm.RequestImageHandleText(image, c.cappedWidth, c.cappedHeight, nil),
			}})
	}
}

func TestPricesSentDimensionsWhenProjectionChangesTheTokenGrid(t *testing.T) {
	image := pricingRef("portrait", 1224, 1429)
	wantPrices(t, priceImages(visionConnection(t, nil), "vision", nil, pricingBlock(image)),
		[]llm.LlmImageRequestPrice{{
			VisualTokens: 992,
			Text:         llm.RequestImageHandleText(image, 1187, 1386, nil),
		}})
}

func TestHonorsANumericPixelBudgetOverride(t *testing.T) {
	image := pricingRef("photo", 4096, 4096)
	connection := mustConnection(t, Options{"models": []any{
		map[string]any{"id": "vision", "inputModalities": []any{"text", "image"}, "imagePixelBudget": 640_000},
	}})
	wantPrices(t, priceImages(connection, "vision", nil, pricingBlock(image)),
		[]llm.LlmImageRequestPrice{{
			VisualTokens: 422,
			Text:         llm.RequestImageHandleText(image, 800, 800, nil),
		}})
}

func TestHonorsTheLowDetailPixelBudgetPreset(t *testing.T) {
	image := pricingRef("photo", 4096, 4096)
	connection := mustConnection(t, Options{"models": []any{
		map[string]any{"id": "vision", "inputModalities": []any{"text", "image"}, "imagePixelBudget": "low"},
	}})
	prices := priceImages(connection, "vision", nil, pricingBlock(image))
	if len(prices) != 1 || prices[0].VisualTokens != 184 {
		t.Fatalf("%+v", prices)
	}
}

func TestBuildsHandleAndPlaceholderTextThroughTheSuppliedAccessResolution(t *testing.T) {
	access := &llm.ImageAttachmentAccess{ReadonlyPath: "/world/attachments/photo.png"}
	resolve := func(llm.ImageAttachmentRef) *llm.ImageAttachmentAccess { return access }
	first := pricingRef("first", 800, 800)
	second := pricingRef("second", 800, 800)
	prices := priceImages(visionConnection(t, nil), "vision", resolve, pricingBlock(first, true), pricingBlock(second))
	wantPrices(t, prices, []llm.LlmImageRequestPrice{
		{VisualTokens: 0, Text: llm.OffloadedImageText(first, access)},
		{VisualTokens: 422, Text: llm.RequestImageHandleText(second, 800, 800, access)},
	})
	if !strings.Contains(prices[1].Text, "/world/attachments/photo.png") {
		t.Fatal(prices[1].Text)
	}
}

func TestPricesSurfaceOffloadedOccurrencesAsPlaceholderText(t *testing.T) {
	images := []llm.ImageAttachmentRef{
		pricingRef("first", 800, 800), pricingRef("second", 800, 800), pricingRef("third", 800, 800),
	}
	connection := visionConnection(t, Options{"maxImagesPerRequest": 1, "imageOffloadCountQuantum": 1})
	prices := priceImages(connection, "vision", nil,
		pricingBlock(images[0], true), pricingBlock(images[1]), pricingBlock(images[2]))
	wantPrices(t, prices, []llm.LlmImageRequestPrice{
		{VisualTokens: 0, Text: llm.OffloadedImageText(images[0], nil)},
		{VisualTokens: 422, Text: llm.RequestImageHandleText(images[1], 800, 800, nil)},
		{VisualTokens: 422, Text: llm.RequestImageHandleText(images[2], 800, 800, nil)},
	})
}

func TestPricesARetainedOversizedOccurrenceAtItsVisualPrice(t *testing.T) {
	oversized := pricingRef("first", 800, 800, 5*1024*1024)
	connection := visionConnection(t, Options{"maxRequestFilesBytes": 4 * 1024 * 1024, "imageOffloadByteQuantum": 1})
	prices := priceImages(connection, "vision", nil, pricingBlock(oversized))
	if len(prices) != 1 || prices[0].VisualTokens != 422 {
		t.Fatalf("%+v", prices)
	}
}

func TestExposesTheImageTargetUsedByRequestPreparation(t *testing.T) {
	source := pricingRef("screenshot", 1000, 1000, 60_000)
	adapter := testAdapter(t, Options{"models": []any{
		map[string]any{"id": "vision", "inputModalities": []any{"text", "image"}, "imagePixelBudget": 10_000, "imageTargetBytes": 50_000},
	}})
	target, err := adapter.ImageRequestTarget("deepseek", "vision", source)
	if err != nil {
		t.Fatal(err)
	}
	want := llm.ImageRequestTarget{Width: 100, Height: 100, MaxImageBytes: 32 * 1024 * 1024, ImageTargetBytes: 50_000}
	if target != want {
		t.Fatalf("%+v", target)
	}
	if _, err := adapter.ImageRequestTarget("deepseek", "missing", source); err == nil || !strings.Contains(err.Error(), "no declared image projection") {
		t.Fatalf("%v", err)
	}
}
