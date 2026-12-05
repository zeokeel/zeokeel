// Port of DSH packages/llm/llm-deepseek/src/listing.ts.
//
// DeepSeek `GET /models` listing: one authenticated request and per-entry
// decoding.

package llmdeepseek

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	packagemanifest "github.com/zeokeel/zeokeel/packages/util/package-manifest"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

var (
	listedModalities = []llm.ModelModality{llm.ModalityText, llm.ModalityImage}
	badgeTones       = []string{"neutral", "info", "success", "warning"}
	languageID       = regexp.MustCompile(`^[a-z]{2,8}(?:-[a-z0-9]{1,8})*$`)
)

// MaxBadgeTextLength is the longest badge text this build displays, in
// user-perceived characters, for every translation.
const MaxBadgeTextLength = 12

// ListingTimeout is the code of a listing deadline's timeout reason;
// RequestModelListing reports it as TIMEOUT.
const ListingTimeout = "MODEL_LISTING_TIMEOUT"

// ModelListingURL is the listing endpoint of a Messages root: `/models` at the
// origin of baseURL, the only origin that receives the route's credential.
func ModelListingURL(baseURL string) (string, error) {
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("Invalid URL")
	}
	return origin(baseURL) + "/models", nil
}

// origin is URL.origin for an http(s) URL.
func origin(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return "null"
	}
	host := strings.ToLower(parsed.Host)
	if (parsed.Scheme == "https" && strings.HasSuffix(host, ":443")) || (parsed.Scheme == "http" && strings.HasSuffix(host, ":80")) {
		host = host[:strings.LastIndexByte(host, ':')]
	}
	return parsed.Scheme + "://" + host
}

// ClientRequirement is the requirement one listing entry declares under this
// client's product token: kind "none", "min-version" (with Version), or
// "invalid".
type ClientRequirement struct {
	Kind    string
	Version string
}

// ListedFacts are the capabilities a usable listing entry declares, in
// catalog vocabulary.
type ListedFacts struct {
	InputModalities []llm.ModelModality
	ContextWindow   *float64
	MaxOutputTokens *float64
	// SystemPromptUpdate is "in-history", "leading-only", or "" (undeclared).
	SystemPromptUpdate string
	// ToolUpdate is "in-history", "addition-only", "leading-only", or "".
	ToolUpdate string
}

// ListedBadge is a badge one listing entry declares (Kind "badge"), or why
// this build cannot display it (Kind "invalid" with Reason).
type ListedBadge struct {
	Kind   string
	Badge  llm.LlmModelBadge
	Reason string
}

// ListedCapabilities are declared capabilities, or why the Messages transport
// cannot drive the model.
type ListedCapabilities struct {
	Usable bool
	Facts  ListedFacts
	Reason string
}

// ListingEntry is one decoded listing entry; unusable capabilities never hide
// its id, name, or requirement.
type ListingEntry struct {
	ID string
	// Name is the display name, when non-empty.
	Name         *string
	Requirement  ClientRequirement
	Capabilities ListedCapabilities
	// Badge is absent when the entry declares none.
	Badge *ListedBadge
}

// ModelListing is a decoded listing with at least one entry.
type ModelListing struct {
	Entries []ListingEntry
	// Skipped counts rows without a usable id, and repeated ids.
	Skipped int
}

func fieldsOf(node *jsonNode) *jsonNode {
	if node != nil && node.kind == '{' {
		return node
	}
	return nil
}

func (n *jsonNode) get(key string) *jsonNode {
	if n == nil || n.kind != '{' {
		return nil
	}
	return n.fields[key]
}

func isNull(node *jsonNode) bool { return node != nil && node.kind == '0' }

// knownModalities returns the listed modalities this build sends, in listing
// order without repeats; ok=false when the value is not an array.
func knownModalities(node *jsonNode) ([]llm.ModelModality, bool) {
	if node == nil || node.kind != '[' {
		return nil, false
	}
	indexOf := func(modality string) int {
		for i, item := range node.items {
			if item.kind == 's' && item.str == modality {
				return i
			}
		}
		return -1
	}
	out := []llm.ModelModality{}
	for _, modality := range listedModalities {
		if indexOf(modality) >= 0 {
			out = append(out, modality)
		}
	}
	slices.SortStableFunc(out, func(a, b string) int { return indexOf(a) - indexOf(b) })
	return out, true
}

// capacity reads a declared capacity: (nil, true) when absent, ok=false when
// not a positive safe integer.
func capacity(node *jsonNode) (*float64, bool) {
	if node == nil {
		return nil, true
	}
	if node.kind == 'n' && isSafeInteger(node.num) && node.num > 0 {
		return ptr(node.num), true
	}
	return nil, false
}

func requirementOf(entry *jsonNode) ClientRequirement {
	declaredRequirements := entry.get("client_requirements")
	if declaredRequirements == nil {
		return ClientRequirement{Kind: "none"}
	}
	requirements := fieldsOf(declaredRequirements)
	if requirements == nil {
		return ClientRequirement{Kind: "invalid"}
	}
	declared := requirements.get(llm.AppIdentityDefault.Product)
	if declared == nil {
		return ClientRequirement{Kind: "none"}
	}
	own := fieldsOf(declared)
	if own == nil {
		return ClientRequirement{Kind: "invalid"}
	}
	minVersion := own.get("min_version")
	if minVersion == nil {
		return ClientRequirement{Kind: "none"}
	}
	if minVersion.kind == 's' && minVersion.str != "" {
		return ClientRequirement{Kind: "min-version", Version: minVersion.str}
	}
	return ClientRequirement{Kind: "invalid"}
}

func isJSWhitespace(r rune) bool {
	switch r {
	case 0x09, 0x0A, 0x0B, 0x0C, 0x0D, 0x20, 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return r >= 0x2000 && r <= 0x200A
}

func bidiControl(r rune) bool {
	return r == 0x061C || r == 0x200E || r == 0x200F || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069)
}

// unreadableBadgeCharacter is /[\p{Cc}\p{Zl}\p{Zp}\p{Bidi_Control}]/u.
func unreadableBadgeCharacter(r rune) bool {
	return unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) || bidiControl(r)
}

// defaultIgnorable approximates \p{Default_Ignorable_Code_Point}.
func defaultIgnorable(r rune) bool {
	if unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) || unicode.Is(unicode.Variation_Selector, r) {
		return true
	}
	switch {
	case r == 0x00AD, r == 0x034F, r == 0x061C, r == 0x115F, r == 0x1160, r == 0x17B4, r == 0x17B5, r == 0x3164, r == 0xFEFF, r == 0xFFA0:
		return true
	case r >= 0x180B && r <= 0x180F, r >= 0x200B && r <= 0x200F, r >= 0x202A && r <= 0x202E, r >= 0x2060 && r <= 0x206F,
		r >= 0xFFF0 && r <= 0xFFF8, r >= 0x1BCA0 && r <= 0x1BCA3, r >= 0x1D173 && r <= 0x1D17A, r >= 0xE0000 && r <= 0xE0FFF:
		return true
	}
	return false
}

// graphemeCount approximates Intl.Segmenter grapheme counting: marks,
// joiners, variation selectors, and emoji modifiers extend the preceding
// cluster, and a zero-width joiner joins the next character to it.
func graphemeCount(text string) int {
	count := 0
	joined := false
	for _, r := range text {
		extend := unicode.Is(unicode.M, r) || r == 0x200D || unicode.Is(unicode.Variation_Selector, r) || (r >= 0x1F3FB && r <= 0x1F3FF) || (r >= 0xE0020 && r <= 0xE007F)
		if count > 0 && (extend || joined) {
			joined = r == 0x200D
			continue
		}
		joined = r == 0x200D
		count++
	}
	return count
}

// badgeText is one trimmed, visible badge text on one line, without control
// characters and at most MaxBadgeTextLength graphemes.
func badgeText(node *jsonNode) (string, bool) {
	if node == nil || node.kind != 's' {
		return "", false
	}
	text := strings.TrimFunc(node.str, isJSWhitespace)
	visible := strings.IndexFunc(text, func(r rune) bool { return !unicode.Is(unicode.White_Space, r) && !defaultIgnorable(r) }) >= 0
	unreadable := strings.IndexFunc(node.str, unreadableBadgeCharacter) >= 0
	if graphemeCount(text) <= MaxBadgeTextLength && visible && !unreadable {
		return text, true
	}
	return "", false
}

// localizedBadgeText reads a literal badge text, or translations keyed by
// lowercase language id that include English.
func localizedBadgeText(node *jsonNode) (packagemanifest.LocalizedText, bool) {
	if node != nil && node.kind == 's' {
		text, ok := badgeText(node)
		return packagemanifest.PlainText(text), ok
	}
	variants := fieldsOf(node)
	if variants == nil {
		return packagemanifest.LocalizedText{}, false
	}
	locales := []packagemanifest.LocaleText{}
	hasEnglish := false
	for _, language := range variants.keys {
		text, ok := badgeText(variants.fields[language])
		if !languageID.MatchString(language) || !ok {
			return packagemanifest.LocalizedText{}, false
		}
		locales = append(locales, packagemanifest.LocaleText{Language: language, Text: text})
		hasEnglish = hasEnglish || language == "en"
	}
	if !hasEnglish {
		return packagemanifest.LocalizedText{}, false
	}
	return packagemanifest.LocalizedText{Locales: locales}, true
}

// ownMetadata is this client's entry in a listing entry's `client_metadata`,
// as diagnostics name it.
var ownMetadata = fmt.Sprintf(`client_metadata["%s"]`, llm.AppIdentityDefault.Product)

// optionalFields reads an optional object field: (nil, true) when absent or
// null, ok=false when it is not an object.
func optionalFields(node *jsonNode) (*jsonNode, bool) {
	if node == nil || isNull(node) {
		return nil, true
	}
	if fields := fieldsOf(node); fields != nil {
		return fields, true
	}
	return nil, false
}

func badgeOf(entry *jsonNode) *ListedBadge {
	// `null` at any level declares no badge, like an absent field; this build ships none to fall back on.
	metadata, ok := optionalFields(entry.get("client_metadata"))
	if !ok {
		return &ListedBadge{Kind: "invalid", Reason: "client_metadata is not an object"}
	}
	own, ok := optionalFields(metadata.get(llm.AppIdentityDefault.Product))
	if !ok {
		return &ListedBadge{Kind: "invalid", Reason: ownMetadata + " is not an object"}
	}
	declared, ok := optionalFields(own.get("badge"))
	if !ok {
		return &ListedBadge{Kind: "invalid", Reason: ownMetadata + ".badge is not an object"}
	}
	if declared == nil {
		return nil
	}
	text, ok := localizedBadgeText(declared.get("text"))
	if !ok {
		return &ListedBadge{Kind: "invalid", Reason: ownMetadata + `.badge.text is not a string or an object of lowercase language ids including "en", ` +
			fmt.Sprintf("each text 1 to %d characters on one line", MaxBadgeTextLength)}
	}
	// An absent or unrecognized tone keeps the text at the least emphasis.
	tone := "neutral"
	if declaredTone := declared.get("tone"); declaredTone != nil && declaredTone.kind == 's' && slices.Contains(badgeTones, declaredTone.str) {
		tone = declaredTone.str
	}
	return &ListedBadge{Kind: "badge", Badge: llm.LlmModelBadge{Text: text, Tone: tone}}
}

func capabilitiesOf(entry *jsonNode) ListedCapabilities {
	messages := fieldsOf(fieldsOf(entry.get("api_capabilities")).get("anthropic_messages"))
	if messages == nil {
		return ListedCapabilities{Reason: "declares no api_capabilities.anthropic_messages"}
	}
	outputs := []llm.ModelModality{llm.ModalityText}
	if declared := entry.get("output_modalities"); declared != nil {
		outputs, _ = knownModalities(declared)
	}
	if !slices.Contains(outputs, llm.ModalityText) {
		return ListedCapabilities{Reason: "declares no text output"}
	}
	inputs := []llm.ModelModality{llm.ModalityText}
	if declared := entry.get("input_modalities"); declared != nil {
		var ok bool
		if inputs, ok = knownModalities(declared); !ok {
			inputs = nil
		}
	}
	if len(inputs) == 0 {
		return ListedCapabilities{Reason: "declares no input modality DeepSeek Harness supports"}
	}
	contextWindow, contextOK := capacity(entry.get("context_window"))
	maxOutputTokens, outputOK := capacity(entry.get("max_output_tokens"))
	if !contextOK || !outputOK {
		return ListedCapabilities{Reason: "declares an invalid context_window or max_output_tokens"}
	}
	facts := ListedFacts{InputModalities: inputs, ContextWindow: contextWindow, MaxOutputTokens: maxOutputTokens}
	// `null` declares nothing, like an absent field, so a serializer that writes empty values as null keeps this build's knowledge.
	if promptUpdate := messages.get("system_prompt_update"); promptUpdate != nil && !isNull(promptUpdate) {
		facts.SystemPromptUpdate = "leading-only"
		if promptUpdate.kind == 's' && promptUpdate.str == "in-history" {
			facts.SystemPromptUpdate = "in-history"
		}
	}
	if toolUpdate := messages.get("tool_update"); toolUpdate != nil && !isNull(toolUpdate) {
		facts.ToolUpdate = "leading-only"
		if toolUpdate.kind == 's' && (toolUpdate.str == "in-history" || toolUpdate.str == "addition-only") {
			facts.ToolUpdate = toolUpdate.str
		}
	}
	return ListedCapabilities{Usable: true, Facts: facts}
}

// ParseModelListing decodes one `/models` body entry by entry: the entries
// with a usable id, in listing order. It fails with INVALID_RESPONSE when the
// body has no `data` array or no usable entry.
func ParseModelListing(body []byte) (ModelListing, error) {
	root, err := parseOrderedJSON(body)
	if err != nil {
		root = nil
	}
	return parseModelListingNode(root)
}

func parseModelListingNode(root *jsonNode) (ModelListing, error) {
	data := fieldsOf(root).get("data")
	if data == nil || data.kind != '[' {
		return ModelListing{}, llm.NewLlmError(`DeepSeek model listing has no "data" array`, "INVALID_RESPONSE", nil)
	}
	entries := []ListingEntry{}
	seen := map[string]bool{}
	for _, row := range data.items {
		entry := fieldsOf(row)
		id := entry.get("id")
		if entry == nil || id == nil || id.kind != 's' || id.str == "" || seen[id.str] {
			continue
		}
		seen[id.str] = true
		listed := ListingEntry{ID: id.str, Requirement: requirementOf(entry), Capabilities: capabilitiesOf(entry), Badge: badgeOf(entry)}
		if name := entry.get("name"); name != nil && name.kind == 's' && name.str != "" {
			listed.Name = ptr(name.str)
		}
		entries = append(entries, listed)
	}
	if len(entries) == 0 {
		return ModelListing{}, llm.NewLlmError("DeepSeek model listing contains no model entry", "INVALID_RESPONSE", nil)
	}
	return ModelListing{Entries: entries, Skipped: len(data.items) - len(entries)}, nil
}

// ListingLoader performs one listing request sending headers; ctx carries the
// ListingTimeout request deadline.
type ListingLoader func(ctx context.Context, url string, headers map[string]string) (ModelListing, error)

// RequestModelListing requests and decodes one model listing. Redirects
// fail, so credentials stay on the requested origin. It reports TIMEOUT when
// a ListingTimeout deadline elapses before a complete body, ABORTED for
// another abort, TRANSPORT for a network failure, HTTP_<status> for a non-2xx
// answer, and INVALID_RESPONSE for a body that is not a JSON listing.
func RequestModelListing(ctx context.Context, target string, headers map[string]string) (ModelListing, error) {
	return requestModelListingWith(defaultHTTPClient, ctx, target, headers)
}

func requestModelListingWith(client HTTPDoer, ctx context.Context, target string, headers map[string]string) (ModelListing, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	fetchFailure := func(cause error) error {
		if expired := timeout.TimeoutOf(ctx, ListingTimeout); expired != nil {
			return llm.NewLlmError(fmt.Sprintf("DeepSeek model listing request to %s timed out after %s ms", target, jsString(expired.TimeoutMs)), "TIMEOUT", &llm.LlmErrorOptions{Cause: cause})
		}
		if ctx.Err() != nil {
			return llm.NewLlmError(fmt.Sprintf("DeepSeek model listing request to %s was aborted", target), "ABORTED", &llm.LlmErrorOptions{Cause: cause})
		}
		return llm.NewLlmError("could not reach "+target, "TRANSPORT", &llm.LlmErrorOptions{Cause: cause})
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return ModelListing{}, fetchFailure(err)
	}
	attribution, err := llm.AttributionHeaders(nil)
	if err != nil {
		return ModelListing{}, err
	}
	for name, value := range attribution {
		request.Header.Set(name, value)
	}
	request.Header.Set("accept", "application/json")
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response, err := client.Do(request)
	if err != nil {
		return ModelListing{}, fetchFailure(err)
	}
	defer response.Body.Close()
	text, err := io.ReadAll(response.Body)
	if err != nil {
		return ModelListing{}, fetchFailure(err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return ModelListing{}, llm.NewLlmError(fmt.Sprintf("%s answered HTTP %d", target, response.StatusCode), fmt.Sprintf("HTTP_%d", response.StatusCode),
			&llm.LlmErrorOptions{Status: ptr(response.StatusCode)})
	}
	root, err := parseOrderedJSON(text)
	if err != nil {
		return ModelListing{}, llm.NewLlmError(target+" did not answer with JSON", "INVALID_RESPONSE", &llm.LlmErrorOptions{Cause: err})
	}
	return parseModelListingNode(root)
}
