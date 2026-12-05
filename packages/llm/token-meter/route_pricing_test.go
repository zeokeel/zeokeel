// Port of DSH packages/llm/token-meter/tests/route-pricing.spec.ts.

package tokenmeter

import (
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/compaction/compaction-image-offload"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

const (
	visualTokens = 100
	handleText   = "Image handle text"
)

// pricingAdapter is the DSH adapter double declaring fixed per-occurrence
// image prices for one route.
type pricingAdapter struct {
	pricing func(model string) llm.LlmImageRequestPricing
}

func (a *pricingAdapter) Stream(*llm.GenerateOptions) llm.ChunkStream {
	return func(func(llm.StreamChunk, error) bool) {}
}

func (a *pricingAdapter) ImageRequestPricing(_, model string) llm.LlmImageRequestPricing {
	return a.pricing(model)
}

// fixedPricing prices every occurrence at the fixed visual tokens and handle text.
type fixedPricing struct{}

func (fixedPricing) PriceImages(images []llm.ContentBlock) []llm.LlmImageRequestPrice {
	prices := make([]llm.LlmImageRequestPrice, len(images))
	for index := range images {
		prices[index] = llm.LlmImageRequestPrice{VisualTokens: visualTokens, Text: handleText}
	}
	return prices
}

// routeHarness mounts the meter with a pricing adapter and the request-file
// projection services.
func routeHarness(t *testing.T, pricing func(string) llm.LlmImageRequestPricing) (*harness, *session.Session) {
	t.Helper()
	ctx := newTestContext(t)
	store := mustPluginStore(t, ctx)
	mustPlugin(t, ctx, sp.Plugin{})
	// DSH's route-pricing test passes the offload projection to Session.create;
	// the Go store registers the same definition on its fiber.
	if _, err := store.RegisterMessageProjection(ctx, compactionimageoffload.ImageOffloadProjection); err != nil {
		t.Fatal(err)
	}
	// DSH provides `attachments` and `fs` doubles; the Go llm runtime reads the
	// same structural faces from the request-file projection path.
	if _, err := ctx.Provide(testAttachmentsKey, llm.AttachmentHostPaths(routeAttachmentPaths{})); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Provide(testFSKey, llm.ProcessPathMapper(routeProcessPaths{})); err != nil {
		t.Fatal(err)
	}
	runtime := llm.NewLlmRuntime(ctx)
	if _, err := ctx.Provide(llm.Key, runtime); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.RegisterAdapter(ctx, []string{"mock"}, &pricingAdapter{pricing: pricing}); err != nil {
		t.Fatal(err)
	}
	mustPlugin(t, ctx, Plugin{})
	meter, _ := ctx.Get(Key)
	registry, _ := ctx.Get(sp.Key)
	s, err := store.Create(ctx, "route-priced", nil)
	if err != nil {
		t.Fatal(err)
	}
	return &harness{ctx: ctx, meter: meter, store: store, reg: registry, session: s}, s
}

// testAttachmentsKey / testFSKey are the structural service faces the llm
// runtime resolves by name (DSH `ctx.get('attachments')` / `ctx.get('fs')`).
var (
	testAttachmentsKey = cordis.NewServiceKey[llm.AttachmentHostPaths]("attachments")
	testFSKey          = cordis.NewServiceKey[llm.ProcessPathMapper]("fs")
)

// routeAttachmentPaths is the `attachments` double: host paths under /host.
type routeAttachmentPaths struct{}

func (routeAttachmentPaths) ImageHostPath(ref llm.ImageAttachmentRef) (string, bool, error) {
	return "/host/" + string(ref.AttachmentID), true, nil
}

func (routeAttachmentPaths) FileHostPath(ref llm.FileAttachmentRef) (string, bool, error) {
	return "/host/" + ref.Name, true, nil
}

// routeProcessPaths is the `fs` double mapping /host to /sandbox.
type routeProcessPaths struct{}

func (routeProcessPaths) ProcessPathFromHostPath(hostPath string) (string, bool) {
	return strings.Replace(hostPath, "/host/", "/sandbox/", 1), true
}

// routedMessageTokens is the route price of one image-bearing message under
// the fixed pricing double.
func routedMessageTokens(message llm.Message) int {
	imageFree := message
	imageFree.Content = nil
	for _, block := range message.Content {
		if block.Type != llm.BlockImage {
			imageFree.Content = append(imageFree.Content, block)
		}
	}
	return EstimateMessage(imageFree) + visualTokens + EstimateContent([]llm.ContentBlock{llm.TextBlock(handleText)})
}

func TestPricesFileBlocksAsTheExactHandleText(t *testing.T) {
	h, s := routeHarness(t, func(string) llm.LlmImageRequestPricing { return nil })
	message := llm.CreateUserMessage([]llm.ContentBlock{llm.FileBlock(fileRef("archive.zip"))}, llm.MessageSource{Kind: "user"})
	mustAppend(t, s, session.EventUserMessage, message, &session.SurfaceIntent{SurfaceOp: session.AppendOp})

	measurement := mustMeasure(t, h.meter, s, nil)
	projected := llm.ProjectFilesToText([]llm.Message{message}, func(file llm.FileAttachmentRef) (string, bool) {
		return "/sandbox/" + file.Name, true
	})[0]
	eq(t, measurement.Nodes[0].Tokens, EstimateMessage(projected))
	if measurement.Nodes[0].Tokens <= EstimateMessage(message) {
		t.Fatalf("projected file price %d did not exceed the heuristic %d", measurement.Nodes[0].Tokens, EstimateMessage(message))
	}
}

func TestPricesFirstMultimodalRequestWithRoutedVisualTokens(t *testing.T) {
	h, s := routeHarness(t, func(string) llm.LlmImageRequestPricing { return fixedPricing{} })
	message := imageMessage("photo", "look at this")
	mustAppend(t, s, session.EventUserMessage, message, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	appendHeader(t, s, header("mock", "vision"))

	measurement := mustMeasure(t, h.meter, s, nil)
	expected := routedMessageTokens(message)
	eq(t, len(measurement.Nodes), 1)
	eq(t, measurement.Nodes[0].Tokens, expected)
	eq(t, measurement.Nodes[0].HeuristicTokens, EstimateMessage(message))
	if measurement.Nodes[0].Tokens <= measurement.Nodes[0].HeuristicTokens {
		t.Fatal("route price did not exceed the heuristic price")
	}
	eq(t, measurement.Baseline.Kind, BaselineEstimated)
	eq(t, measurement.SurfaceTokens, expected)
	eq(t, measurement.TotalTokens, expected)
	breakdown := projectedBreakdown(t, h, s)
	eq(t, breakdown, ContextBreakdownProjection{MessageTokens: EstimateMessage(message)})
	if breakdown.MessageTokens == measurement.SurfaceTokens {
		t.Fatal("breakdown followed route pricing")
	}
}

func TestAddsAPostAnchorImageAtItsRoutedPriceOnTopOfUsage(t *testing.T) {
	h, s := routeHarness(t, func(string) llm.LlmImageRequestPricing { return fixedPricing{} })
	usageValue := llm.TokenUsage{InputTokens: 5000, OutputTokens: 50}
	appendSuccessfulCall(t, s, header("mock", "vision"), successfulCallOptions{Usage: &usageValue})
	before := mustMeasure(t, h.meter, s, nil)
	eq(t, before.Baseline.Kind, BaselineUsage)
	eq(t, before.Baseline.Tokens, 5050)

	message := imageMessage("fresh", "look at this")
	mustAppend(t, s, session.EventUserMessage, message, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	after := mustMeasure(t, h.meter, s, nil)
	eq(t, after.Baseline.Tokens, 5050)
	eq(t, after.SurfaceDeltaTokens-before.SurfaceDeltaTokens, routedMessageTokens(message))
	eq(t, after.TotalTokens, 5050+after.SurfaceDeltaTokens)
}

func TestRepricesTheSurfaceUnderTheSubstitutionPricingOfATextOnlyRoute(t *testing.T) {
	const placeholder = "[image omitted for the text-only route]"
	substitution := substitutionPricing{placeholder: placeholder}
	h, s := routeHarness(t, func(model string) llm.LlmImageRequestPricing {
		if model == "vision" {
			return fixedPricing{}
		}
		return substitution
	})
	message := imageMessage("photo", "look at this")
	mustAppend(t, s, session.EventUserMessage, message, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	appendHeader(t, s, header("mock", "vision"))

	textOnlyHeader := header("mock", "text-only")
	textOnly := mustMeasure(t, h.meter, s, &textOnlyHeader)
	imageFree := message
	imageFree.Content = nil
	for _, block := range message.Content {
		if block.Type != llm.BlockImage {
			imageFree.Content = append(imageFree.Content, block)
		}
	}
	eq(t, textOnly.Nodes[0].Tokens, EstimateMessage(imageFree)+EstimateContent([]llm.ContentBlock{llm.TextBlock(placeholder)}))
	if textOnly.TotalTokens >= mustMeasure(t, h.meter, s, nil).TotalTokens {
		t.Fatal("text-only route did not price below the vision route")
	}
}

func TestKeepsTheFixedHeuristicForRoutesWithoutPricing(t *testing.T) {
	h, s := routeHarness(t, func(string) llm.LlmImageRequestPricing { return nil })
	message := imageMessage("photo", "look at this")
	mustAppend(t, s, session.EventUserMessage, message, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	appendHeader(t, s, header("mock", "vision"))
	declared := mustMeasure(t, h.meter, s, nil)
	eq(t, declared.Nodes[0].Tokens, EstimateMessage(message))

	unknown := session.CanonicalHeader(session.EpochHeader{Config: llm.LlmCallConfig{Provider: "unregistered", Model: "any"}})
	unknownRoute := mustMeasure(t, h.meter, s, &unknown)
	eq(t, unknownRoute.Nodes[0].Tokens, EstimateMessage(message))
}

func TestRepricesLoggedOffloadsWithoutChangingIdentitiesOrHeuristics(t *testing.T) {
	const placeholder = "[offloaded]"
	h, s := routeHarness(t, func(string) llm.LlmImageRequestPricing { return markedPricing{placeholder: placeholder} })
	mustAppend(t, s, session.EventTurnStart, session.TurnStartData{Turn: 1}, nil)
	older := imageMessage("older", "look at this")
	newer := imageMessage("newer", "look at this")
	olderSeq := mustAppend(t, s, session.EventUserMessage, older, &session.SurfaceIntent{SurfaceOp: session.AppendOp}).Seq
	mustAppend(t, s, session.EventUserMessage, newer, &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	appendHeader(t, s, header("mock", "vision"))
	before := mustMeasure(t, h.meter, s, nil)
	eq(t, []int{before.Nodes[0].Tokens, before.Nodes[1].Tokens},
		[]int{routedMessageTokens(older), routedMessageTokens(newer)})

	mustAppend(t, s, compactionimageoffload.EventImageOffload, compactionimageoffload.ImageOffloadData{
		Targets: []compactionimageoffload.ImageOffloadTarget{{Seq: olderSeq, ImageIndexes: []int{0}}},
	}, nil)
	after := mustMeasure(t, h.meter, s, nil)
	imageFree := older
	imageFree.Content = nil
	for _, block := range older.Content {
		if block.Type != llm.BlockImage {
			imageFree.Content = append(imageFree.Content, block)
		}
	}
	eq(t, after.Nodes[0].Tokens, EstimateMessage(imageFree)+EstimateContent([]llm.ContentBlock{llm.TextBlock(placeholder)}))
	eq(t, after.Nodes[1].Tokens, routedMessageTokens(newer))
	if after.TotalTokens >= before.TotalTokens {
		t.Fatal("offload did not lower the total")
	}
	for index := range after.Nodes {
		eq(t, after.Nodes[index].Seq, before.Nodes[index].Seq)
		eq(t, after.Nodes[index].HeuristicTokens, before.Nodes[index].HeuristicTokens)
	}
	breakdown := projectedBreakdown(t, h, s)
	total := 0
	for _, node := range after.Nodes {
		total += node.HeuristicTokens
	}
	eq(t, breakdown.MessageTokens, total)

	restored := detachedWith(t, "offloaded-restored", s.Events(),
		[]*session.SessionMessageProjection{compactionimageoffload.ImageOffloadProjection})
	eq(t, mustMeasure(t, h.meter, restored, nil).SurfaceTokens, after.SurfaceTokens)
}

func TestFailsLoudWhenARouteAnswersAMismatchedOccurrenceCount(t *testing.T) {
	h, s := routeHarness(t, func(string) llm.LlmImageRequestPricing { return emptyPricing{} })
	mustAppend(t, s, session.EventUserMessage, imageMessage("photo", "look at this"), &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	appendHeader(t, s, header("mock", "vision"))
	_, err := h.meter.Measure(s, nil)
	if err == nil || !strings.Contains(err.Error(), "route image pricing answered 0 prices for 1 occurrences") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestOffloadsOneOfTwoEqualAttachmentsWithoutRewritingTheAnchor(t *testing.T) {
	const placeholder = "[offloaded]"
	h, s := routeHarness(t, func(string) llm.LlmImageRequestPricing { return markedPricing{placeholder: placeholder} })
	ref := imageRef("same")
	source := mustAppend(t, s, session.EventUserMessage, llm.CreateUserMessage([]llm.ContentBlock{
		llm.ImageBlock(ref), llm.ImageBlock(ref),
	}, llm.MessageSource{Kind: "user"}), &session.SurfaceIntent{SurfaceOp: session.AppendOp})
	usageValue := llm.TokenUsage{InputTokens: 5000, OutputTokens: 10}
	appendSuccessfulCall(t, s, header("mock", "vision"), successfulCallOptions{Usage: &usageValue})
	before := mustMeasure(t, h.meter, s, nil)

	mustAppend(t, s, compactionimageoffload.EventImageOffload, compactionimageoffload.ImageOffloadData{
		Targets: []compactionimageoffload.ImageOffloadTarget{{Seq: source.Seq, ImageIndexes: []int{0}}},
	}, nil)
	after := mustMeasure(t, h.meter, s, nil)
	saving := visualTokens + EstimateContent([]llm.ContentBlock{llm.TextBlock(handleText)}) -
		EstimateContent([]llm.ContentBlock{llm.TextBlock(placeholder)})
	eq(t, after.Baseline.Kind, before.Baseline.Kind)
	eq(t, after.Baseline.Tokens, before.Baseline.Tokens)
	eq(t, after.SurfaceDeltaTokens-before.SurfaceDeltaTokens, -saving)
	eq(t, after.TotalTokens, before.TotalTokens-saving)
	eq(t, after.Nodes[0].HeuristicTokens, before.Nodes[0].HeuristicTokens)

	image, _ := s.DeriveEventMessage(eventAt(t, s, source.Seq))
	if image == nil || len(image.Content) != 2 || !image.Content[0].Offloaded || image.Content[1].Offloaded {
		t.Fatalf("offloaded mark not projected: %#v", image)
	}
	eq(t, EstimateMessage(*image), after.Nodes[0].HeuristicTokens)
}

func TestPricesToolResultImagesThroughTheSameRoutePricing(t *testing.T) {
	h, s := routeHarness(t, func(string) llm.LlmImageRequestPricing { return fixedPricing{} })
	result := llm.CreateToolResultMessage(llm.ToolResultMessageInput{
		CallID: "call-1", Content: []llm.ContentBlock{llm.TextBlock("screenshot below"), llm.ImageBlock(imageRef("nested"))},
	})
	mustAppend(t, s, session.EventToolResult, session.ToolResultData{Turn: 1, Step: 1, Message: result},
		&session.SurfaceIntent{SurfaceOp: session.AppendOp})
	appendHeader(t, s, header("mock", "vision"))
	measurement := mustMeasure(t, h.meter, s, nil)
	imageFree := llm.CreateToolResultMessage(llm.ToolResultMessageInput{
		CallID: "call-1", Content: []llm.ContentBlock{llm.TextBlock("screenshot below")},
	})
	eq(t, measurement.Nodes[0].Tokens,
		EstimateMessage(imageFree)+visualTokens+EstimateContent([]llm.ContentBlock{llm.TextBlock(handleText)}))
}

// substitutionPricing prices every occurrence as text only.
type substitutionPricing struct{ placeholder string }

func (p substitutionPricing) PriceImages(images []llm.ContentBlock) []llm.LlmImageRequestPrice {
	prices := make([]llm.LlmImageRequestPrice, len(images))
	for index := range images {
		prices[index] = llm.LlmImageRequestPrice{Text: p.placeholder}
	}
	return prices
}

// markedPricing prices offloaded occurrences as a placeholder.
type markedPricing struct{ placeholder string }

func (p markedPricing) PriceImages(images []llm.ContentBlock) []llm.LlmImageRequestPrice {
	prices := make([]llm.LlmImageRequestPrice, len(images))
	for index, block := range images {
		if block.Offloaded {
			prices[index] = llm.LlmImageRequestPrice{Text: p.placeholder}
			continue
		}
		prices[index] = llm.LlmImageRequestPrice{VisualTokens: visualTokens, Text: handleText}
	}
	return prices
}

// emptyPricing answers no prices at all (the misalignment double).
type emptyPricing struct{}

func (emptyPricing) PriceImages([]llm.ContentBlock) []llm.LlmImageRequestPrice { return nil }

// eventAt reads one committed event.
func eventAt(t *testing.T, s *session.Session, seq session.SessionSeq) session.SessionEvent {
	t.Helper()
	event, ok := s.EventAt(seq)
	if !ok {
		t.Fatalf("event %d is missing", seq)
	}
	return event
}
