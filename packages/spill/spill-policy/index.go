// Port of DSH packages/spill/spill-policy/src/index.ts.
//
// Token-budgeted tool content with recoverable text and image addresses.
// Post-execute policies settle before retention; canonical program values
// remain intact. Missing recovery storage or image pricing keeps the original
// content and reports the reason through the logger.

package spillpolicy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/tool-registry-ptc"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	tokenmeter "github.com/zeokeel/zeokeel/packages/llm/token-meter"
	"github.com/zeokeel/zeokeel/packages/spill/spill"
	outputretention "github.com/zeokeel/zeokeel/packages/util/output-retention"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "spill-policy"

// Config is the optional result-retention budget. MaxInlineTokens nil disables
// retention.
type Config struct {
	// MaxInlineTokens is the maximum estimated tokens in a retained result,
	// including image descriptors and omission notices.
	MaxInlineTokens *int `json:"maxInlineTokens"`
}

// rawConfig is the wire shape before validation: DSH's `z.number()` admits any
// number and Apply then rejects non-integers with the load-time message.
type rawConfig struct {
	MaxInlineTokens *float64 `json:"maxInlineTokens"`
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("maxInlineTokens", schemastery.Number()),
)

// Service keys for the optional structural faces the full-text projection
// consults (DSH `ctx.get('attachments')` / `ctx.get('fs')`).
var (
	attachmentsKey = cordis.NewServiceKey[llm.AttachmentHostPaths]("attachments")
	fsKey          = cordis.NewServiceKey[llm.ProcessPathMapper]("fs")
)

// gap is the `\n\n[...]\n\n` separator between the retained head and tail.
var gap = llm.TextBlock("\n\n[...]\n\n")

// Plugin is the `spill-policy` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements the DSH `inject`.
func (*Plugin) Inject() []string { return []string{tools.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin (DSH `apply`).
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var raw rawConfig
	if err := schemastery.Decode(value, &raw); err != nil {
		return err
	}
	config := Config{}
	if raw.MaxInlineTokens != nil {
		cap := *raw.MaxInlineTokens
		if cap != float64(int(cap)) {
			return fmt.Errorf("spill-policy: maxInlineTokens must be a non-negative integer (got %v)", cap)
		}
		value := int(cap)
		config.MaxInlineTokens = &value
	}
	return Apply(ctx, config)
}

// Apply mounts token retention for accepted tool results and PTC log copies.
func Apply(ctx cordis.Context, config Config) error {
	if config.MaxInlineTokens == nil {
		return nil
	}
	cap := *config.MaxInlineTokens
	if cap < 0 {
		return fmt.Errorf("spill-policy: maxInlineTokens must be a non-negative integer (got %d)", cap)
	}
	policy := &policy{ctx: ctx, maxTokens: cap}
	if _, err := tools.OnPostExecuteWithOptions(ctx, cordis.EventOptions{Prepend: true}, policy.postExecute); err != nil {
		return err
	}
	_, err := toolregistryptc.OnPtcDispatchLog(ctx, policy.ptcDispatchLog)
	return err
}

// policy is one mounted retention policy.
type policy struct {
	ctx       cordis.Context
	maxTokens int
}

// priceImages returns the exact request cost of each image block: its routed
// visual tokens plus its accompanying descriptor text, keyed by the block's
// canonical JSON (DSH keys its Map by block identity). The map is per call:
// one policy serves concurrent PTC dispatch logs, so it must not keep shared
// mutable state (DSH's Map lives in one synchronous Node turn).
func (p *policy) priceImages(exec *tools.ToolExecution, images []llm.ContentBlock) (map[string]int, error) {
	costs := map[string]int{}
	if len(images) == 0 {
		return costs, nil
	}
	var provider, model string
	haveRoute := false
	if exec != nil && exec.Agent != nil {
		if agentSession := exec.Agent.Session(); agentSession != nil {
			if header := agentSession.RequestHeader(); header != nil {
				provider, model, haveRoute = header.Config.Provider, header.Config.Model, true
			}
		}
		if !haveRoute && exec.Agent.Options() != nil {
			provider, model, haveRoute = exec.Agent.Options().Provider, exec.Agent.Options().Model, true
		}
	}
	var calculator llm.LlmImageRequestPricing
	if haveRoute {
		if runtime, ok := p.ctx.Get(llm.Key); ok && runtime != nil {
			calculator = runtime.ImageRequestPricing(provider, model)
		}
	}
	if calculator == nil {
		return nil, errors.New("the current model has no image token calculator")
	}
	prices := calculator.PriceImages(images)
	if len(prices) != len(images) {
		return nil, errors.New("image token calculator returned an inconsistent occurrence count")
	}
	for index, image := range images {
		cost := prices[index].VisualTokens + tokenmeter.EstimateContent([]llm.ContentBlock{llm.TextBlock(prices[index].Text)})
		key := imageKey(image)
		if _, exists := costs[key]; exists {
			continue
		}
		costs[key] = cost
	}
	return costs, nil
}

// imageKey identifies one image occurrence structurally.
func imageKey(block llm.ContentBlock) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(block)
	return buffer.String()
}

// price is the route cost of one retained block, including its framing.
func (p *policy) price(block llm.ContentBlock, imageCosts map[string]int) int {
	if block.Type == llm.BlockImage {
		if cost, ok := imageCosts[imageKey(block)]; ok {
			return cost
		}
		return 0
	}
	return tokenmeter.EstimateContent([]llm.ContentBlock{block})
}

// fullText is the full ordered text with an execution-readable attachment path
// at each image position.
func (p *policy) fullText(content []llm.ContentBlock) (string, error) {
	var builder strings.Builder
	for _, block := range content {
		if block.Type == llm.BlockText {
			builder.WriteString(block.Text)
			continue
		}
		attachments, haveAttachments := p.ctx.Get(attachmentsKey)
		fsService, haveFS := p.ctx.Get(fsKey)
		if !haveAttachments || !haveFS || attachments == nil || fsService == nil || block.Image == nil {
			return "", fmt.Errorf("image %s has no readable attachment path", imageID(block))
		}
		access, err := llm.ResolveImageAttachmentAccess(attachments, fsService.ProcessPathFromHostPath, *block.Image)
		if err != nil || access == nil {
			return "", fmt.Errorf("image %s has no readable attachment path", imageID(block))
		}
		builder.WriteString("\n[Image: " + jsonString(access.ReadonlyPath) + "; " + string(block.Image.MediaType) + "; " +
			itoa(block.Image.Width) + "x" + itoa(block.Image.Height) + ". Use read_image to view it.]\n")
	}
	return builder.String(), nil
}

// bound recoverably bounds one display copy; failures leave successful tool
// content visible and report the reason through the logger.
func (p *policy) bound(
	exec *tools.ToolExecution, content []llm.ContentBlock, toolName string, callID llm.ToolCallID, label string,
) ([]llm.ContentBlock, bool) {
	if !retainable(content) {
		return nil, false
	}
	retained, err := p.retain(exec, content, toolName, callID, label)
	if err != nil {
		p.warn(fmt.Sprintf("spill-policy: %v; keeping the inline content", err))
		return nil, false
	}
	if retained == nil {
		return nil, false
	}
	return retained, true
}

// retain is the fallible body of bound (DSH's try block).
func (p *policy) retain(
	exec *tools.ToolExecution, content []llm.ContentBlock, toolName string, callID llm.ToolCallID, label string,
) ([]llm.ContentBlock, error) {
	var images []llm.ContentBlock
	for _, block := range content {
		if block.Type == llm.BlockImage {
			images = append(images, block)
		}
	}
	imageCosts, err := p.priceImages(exec, images)
	if err != nil {
		return nil, err
	}
	total := 0
	for _, block := range content {
		total += p.price(block, imageCosts)
	}
	if total <= p.maxTokens {
		return nil, nil
	}
	owner, ok := spillOwner(exec)
	if !ok {
		return nil, fmt.Errorf("no session owner for %s %s", toolName, label)
	}
	store, ok := p.ctx.Get(spill.Key)
	if !ok || store == nil {
		return nil, errors.New("no ctx.spillStore backend loaded")
	}
	full, err := p.fullText(content)
	if err != nil {
		return nil, err
	}
	ref, err := store.SaveText(context.Background(), spill.SaveTextSpill{
		Owner:         spill.SpillOwner{SessionID: owner},
		Source:        spill.SpillSource{Kind: spill.SourceTool, ToolName: toolName, CallID: callID, Label: label},
		SuggestedName: toolName + ".txt",
		Content:       full,
	})
	if err != nil {
		return nil, err
	}
	totalBytes := 0
	for _, block := range content {
		if block.Type == llm.BlockText {
			totalBytes += len(block.Text)
		}
	}
	notice := func(bytes, count int) llm.ContentBlock {
		return llm.TextBlock(FormatSpillNotice(
			outputretention.Omitted{Kind: outputretention.OmittedExact, Count: bytes},
			NoticeRef{Locator: string(ref.Locator), RetrievalHint: ref.RetrievalHint}, count,
		))
	}
	worst := notice(totalBytes, len(images))
	price := func(block llm.ContentBlock) int { return p.price(block, imageCosts) }
	reserved := price(gap) + price(llm.TextBlock("\n\n"+worst.Text))
	if price(worst) > p.maxTokens {
		return nil, fmt.Errorf("spill notice for %s exceeds maxInlineTokens", toolName)
	}
	budget := p.maxTokens - reserved
	if budget < 0 {
		budget = 0
	}
	kept := RetainContent(content, budget, price)
	footer := notice(kept.OmittedBytes, kept.OmittedImages)
	var result []llm.ContentBlock
	if len(kept.Head)+len(kept.Tail) == 0 {
		result = []llm.ContentBlock{footer}
	} else {
		result = append(result, kept.Head...)
		result = append(result, gap)
		result = append(result, kept.Tail...)
		result = append(result, llm.TextBlock("\n\n"+footer.Text))
	}
	// Adjacent text has one framing cost on the wire and in the spill preview.
	merged := make([]llm.ContentBlock, 0, len(result))
	for _, block := range result {
		if block.Type == llm.BlockText && len(merged) > 0 && merged[len(merged)-1].Type == llm.BlockText {
			merged[len(merged)-1].Text += block.Text
			continue
		}
		merged = append(merged, block)
	}
	return merged, nil
}

// warn reports one contained retention failure.
func (p *policy) warn(message string) {
	p.ctx.Logger().Warn(message, nil)
}

// postExecute is the `tools/post-execute` transformer (DSH prepend: true).
func (p *policy) postExecute(
	c context.Context, exec *tools.ToolExecution, result tools.ToolExecutionResult,
	next func() (tools.PostToolDecision, error),
) (tools.PostToolDecision, error) {
	decision, err := next()
	if err != nil {
		return decision, err
	}
	if decision.Kind != tools.DecisionAccept || decision.HasValue || exec == nil || exec.Name == "read" {
		return decision, nil
	}
	content := decision.Content
	if content == nil {
		content = result.Content
	}
	hasImages := false
	for _, block := range content {
		if block.Type == llm.BlockImage {
			hasImages = true
			break
		}
	}
	// Text-only PTC bindings retain their asynchronous log-only spill path.
	if exec.Parent != nil && !hasImages {
		return decision, nil
	}
	label := "result"
	if exec.Parent != nil {
		label = "dispatch"
	}
	retained, ok := p.bound(exec, content, exec.Name, exec.CallID, label)
	if !ok {
		return decision, nil
	}
	additionalContexts := append([]llm.Message(nil), decision.AdditionalContexts...)
	if exec.Parent != nil && hasImages && !containsImage(retained) {
		additionalContexts = append(additionalContexts, llm.CreateUserMessage(retained, llm.MessageSource{Kind: "ptc-mode"}))
	}
	out := tools.PostToolDecision{Kind: tools.DecisionAccept, Content: retained}
	if len(additionalContexts) > 0 {
		out.AdditionalContexts = additionalContexts
	}
	return out, nil
}

// ptcDispatchLog is the `tools/ptc-dispatch-log` transformer (DSH prepend:
// true).
func (p *policy) ptcDispatchLog(
	c context.Context, dispatch *toolregistryptc.PtcDispatchLog, next func() ([]llm.ContentBlock, error),
) ([]llm.ContentBlock, error) {
	content, err := next()
	if err != nil {
		return content, err
	}
	if dispatch == nil {
		return content, nil
	}
	retained, ok := p.bound(dispatch.Exec, content, dispatch.Name, dispatch.SubCallID, "dispatch")
	if !ok {
		return content, nil
	}
	return retained, nil
}

func containsImage(content []llm.ContentBlock) bool {
	for _, block := range content {
		if block.Type == llm.BlockImage {
			return true
		}
	}
	return false
}

// itoa renders a non-negative int.
func itoa(value int) string { return fmt.Sprintf("%d", value) }

// jsonString is JSON.stringify of a string without HTML escaping.
func jsonString(value string) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return `""`
	}
	return strings.TrimRight(buffer.String(), "\n")
}

// imageID is the attachment identity for error text.
func imageID(block llm.ContentBlock) string {
	if block.Image == nil {
		return ""
	}
	return string(block.Image.AttachmentID)
}
