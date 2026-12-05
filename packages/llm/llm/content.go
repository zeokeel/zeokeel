// Port of DSH packages/llm/llm/src/content.ts.
//
// Content-block structure helpers: image/file request projections and the
// per-route tool-update projection. "Identity" in DSH (returning the same
// array) is reported here as a `changed` result or by returning the input
// slice itself.

package llm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// ImageAttachmentAccess is the execution-world path model tools can use to
// read one normalized attachment.
type ImageAttachmentAccess struct {
	// ReadonlyPath is an absolute path to immutable normalized bytes.
	ReadonlyPath string
}

// ImageAttachmentAccessResolver resolves current execution-world access for
// one durable image reference; nil when unavailable.
type ImageAttachmentAccessResolver func(ref ImageAttachmentRef) *ImageAttachmentAccess

// ResolveImageAttachmentAccess bridges one attachment provider's host object
// location into the mounted tool execution world.
func ResolveImageAttachmentAccess(
	attachments AttachmentHostPaths,
	mapHostPath func(hostPath string) (string, bool),
	ref ImageAttachmentRef,
) (*ImageAttachmentAccess, error) {
	hostPath, ok, err := attachments.ImageHostPath(ref)
	if err != nil || !ok {
		return nil, err
	}
	readonlyPath, ok := mapHostPath(hostPath)
	if !ok {
		return nil, nil
	}
	return &ImageAttachmentAccess{ReadonlyPath: readonlyPath}, nil
}

// quoted is JSON.stringify of a string. encoding/json escapes <, >, & by
// default (and always escapes the U+2028/U+2029 line separators); JSON.stringify
// leaves all of them literal, and these strings are model-visible handle text.
func quoted(value string) string {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return `""`
	}
	text := strings.TrimSuffix(buf.String(), "\n")
	text = strings.ReplaceAll(text, `\u2028`, "\u2028")
	text = strings.ReplaceAll(text, `\u2029`, "\u2029")
	return text
}

func imageIdentity(ref ImageAttachmentRef) string {
	if ref.Name == nil {
		return string(ref.AttachmentID)
	}
	return fmt.Sprintf("%s (%s)", quoted(*ref.Name), ref.AttachmentID)
}

func extension(mediaType ImageMediaType) string {
	switch mediaType {
	case ImagePNG:
		return ".png"
	case ImageJPEG:
		return ".jpg"
	case ImageWebP:
		return ".webp"
	case ImageGIF:
		return ".gif"
	}
	encoded, _ := json.Marshal(string(mediaType))
	panic(fmt.Errorf("unreachable variant in image extension: %s", encoded))
}

func normalizedAccessText(ref ImageAttachmentRef, access ImageAttachmentAccess) string {
	return fmt.Sprintf(" Normalized copy (read-only; may be resized or re-encoded): %s (%dx%dpx, %s).", quoted(access.ReadonlyPath), ref.Width, ref.Height, ref.MediaType) +
		" Source dimensions, format, and byte size may differ." +
		fmt.Sprintf(" Copy to a writable path ending in %s before editing.", extension(ref.MediaType))
}

// sha256Digest8 is `String(id).slice('sha256:'.length, +8)`.
func sha256Digest8(id AttachmentID) string {
	text := string(id)
	start, end := min(len("sha256:"), len(text)), min(len("sha256:")+8, len(text))
	return text[start:end]
}

// TextOnlyImageText is the stable text shown to a model that cannot accept
// one durable image reference.
func TextOnlyImageText(ref ImageAttachmentRef) string {
	return fmt.Sprintf("[image omitted because this model accepts text only; attachment sha256:%s]", sha256Digest8(ref.AttachmentID))
}

// RequestImageHandleText is the stable model-facing handle for one exact
// request image; access may be nil.
func RequestImageHandleText(ref ImageAttachmentRef, width, height int, access *ImageAttachmentAccess) string {
	preview := fmt.Sprintf("Image %s; request preview %dx%dpx.", imageIdentity(ref), width, height)
	if access == nil {
		return preview + " It may be resized or re-encoded; source dimensions, format, and byte size may differ."
	}
	return preview + normalizedAccessText(ref, *access)
}

// OffloadedImageText is the stable per-image placeholder for a request-limit
// omission; access may be nil.
func OffloadedImageText(ref ImageAttachmentRef, access *ImageAttachmentAccess) string {
	identity := fmt.Sprintf("image omitted to fit request image limits; %s.", imageIdentity(ref))
	if access == nil {
		return "[" + identity + " No local normalized image path is available; ask the user to attach it again if needed.]"
	}
	return "[" + identity + normalizedAccessText(ref, *access) + "]"
}

// ContentHasImage reports whether content contains an image block.
func ContentHasImage(content []ContentBlock) bool {
	for _, block := range content {
		if block.Type == BlockImage {
			return true
		}
	}
	return false
}

// ContentHasFile reports whether content contains a file block.
func ContentHasFile(content []ContentBlock) bool {
	for _, block := range content {
		if block.Type == BlockFile {
			return true
		}
	}
	return false
}

// FileHandleText is the stable model-facing handle for one durable file
// reference; readonlyPath "" means no readable path.
func FileHandleText(ref FileAttachmentRef, readonlyPath string, hasPath bool) string {
	identity := fmt.Sprintf("File %s (%d bytes, sha256:%s)", quoted(ref.Name), ref.Bytes, sha256Digest8(ref.AttachmentID))
	if !hasPath {
		return "[" + identity + " was uploaded, but the current execution environment cannot access a readable path. Report that limitation if its contents are needed; do not claim to have read it.]"
	}
	return "[" + identity + ": verbatim read-only copy saved at " + quoted(readonlyPath) + ". Read that path with your file tools when its contents are needed; copy it to a writable location before modifying it. When delegating file work, include this saved path in the delegation prompt; only subagents sharing this execution environment can read it.]"
}

// replaceBlocks rewrites matching blocks, returning the input slice when
// nothing matched.
func replaceBlocks(blocks []ContentBlock, replace func(ContentBlock) (ContentBlock, bool)) ([]ContentBlock, bool) {
	var next []ContentBlock
	for index, block := range blocks {
		if replacement, ok := replace(block); ok {
			if next == nil {
				next = append(make([]ContentBlock, 0, len(blocks)), blocks[:index]...)
			}
			next = append(next, replacement)
			continue
		}
		if next != nil {
			next = append(next, block)
		}
	}
	if next == nil {
		return blocks, false
	}
	return next, true
}

func projectMessages(messages []Message, replace func(ContentBlock) (ContentBlock, bool)) ([]Message, bool) {
	var out []Message
	for index, message := range messages {
		content, changed := replaceBlocks(message.Content, replace)
		if changed {
			if out == nil {
				out = append(make([]Message, 0, len(messages)), messages[:index]...)
			}
			message.Content = content
			out = append(out, message)
			continue
		}
		if out != nil {
			out = append(out, message)
		}
	}
	if out == nil {
		return messages, false
	}
	return out, true
}

// ProjectFilesToText projects request file content into deterministic
// handle text for every model route. resolvePath returns the current
// execution-world read path. The input slice is returned when it holds no
// file.
func ProjectFilesToText(messages []Message, resolvePath func(ref FileAttachmentRef) (string, bool)) []Message {
	out, _ := projectMessages(messages, func(block ContentBlock) (ContentBlock, bool) {
		if block.Type != BlockFile || block.File == nil {
			return block, false
		}
		path, ok := resolvePath(*block.File)
		return TextBlock(FileHandleText(*block.File, path, ok)), true
	})
	return out
}

// ProjectOffloadedImages projects the surface's offloaded occurrences into
// placeholder text for one request.
func ProjectOffloadedImages(messages []Message, placeholder func(ref ImageAttachmentRef) string) []Message {
	out, _ := projectMessages(messages, func(block ContentBlock) (ContentBlock, bool) {
		if block.Type != BlockImage || !block.Offloaded || block.Image == nil {
			return block, false
		}
		return TextBlock(placeholder(*block.Image)), true
	})
	return out
}

// ProjectImagesForTextModel projects image content into stable text for an
// exact text-only model.
func ProjectImagesForTextModel(messages []Message) []Message {
	out, _ := projectMessages(messages, func(block ContentBlock) (ContentBlock, bool) {
		if block.Type != BlockImage || block.Image == nil {
			return block, false
		}
		return TextBlock(TextOnlyImageText(*block.Image)), true
	})
	return out
}

// ProjectedToolUpdates holds request messages and tools after one route's
// tool-update projection.
type ProjectedToolUpdates struct {
	Messages []Message
	Tools    []ToolSchema
	// MessagesChanged / ToolsChanged report whether the projection replaced
	// the input (DSH identity comparison).
	MessagesChanged bool
	ToolsChanged    bool
}

func withoutDeveloperMessages(messages []Message) ([]Message, bool) {
	retained := make([]Message, 0, len(messages))
	for _, message := range messages {
		if message.Role != RoleDeveloper {
			retained = append(retained, message)
		}
	}
	if len(retained) == len(messages) {
		return messages, false
	}
	return retained, true
}

type orderedTools struct {
	names []string
	tools map[string]ToolSchema
}

func newOrderedTools(tools []ToolSchema) *orderedTools {
	o := &orderedTools{tools: map[string]ToolSchema{}}
	for _, tool := range tools {
		o.set(tool)
	}
	return o
}

func (o *orderedTools) set(tool ToolSchema) {
	if _, ok := o.tools[tool.Name]; !ok {
		o.names = append(o.names, tool.Name)
	}
	o.tools[tool.Name] = tool
}

func (o *orderedTools) delete(name string) {
	if _, ok := o.tools[name]; !ok {
		return
	}
	delete(o.tools, name)
	for i, candidate := range o.names {
		if candidate == name {
			o.names = append(o.names[:i:i], o.names[i+1:]...)
			break
		}
	}
}

func (o *orderedTools) values() []ToolSchema {
	out := make([]ToolSchema, len(o.names))
	for i, name := range o.names {
		out[i] = o.tools[name]
	}
	return out
}

func toolDeclarations(history ToolHistory) *orderedTools {
	declarations := newOrderedTools(history.Tools)
	for _, update := range history.Updates {
		for _, tool := range update.Additions {
			if _, ok := declarations.tools[tool.Name]; !ok {
				// Later additions activate these definitions at their recorded position.
				tool.DeferLoading = true
				declarations.set(tool)
			}
		}
	}
	return declarations
}

// rebaseAdditionOnlyHistory rebuilds declarations on removals or additions
// to an empty set, where the request prefix changes.
func rebaseAdditionOnlyHistory(history ToolHistory, messages map[MessageID][]ContentBlock) ToolHistory {
	available := newOrderedTools(history.Tools)
	baseline := history.Tools
	retainedFrom := 0
	for index, update := range history.Updates {
		additions := newOrderedTools(update.Additions)
		reset := len(available.names) == 0 && len(additions.names) > 0
		for _, block := range messages[update.MessageID] {
			switch block.Type {
			case BlockToolAddition:
				tool := additions.tools[block.ToolName]
				tool.DeferLoading = false
				available.set(tool)
			case BlockToolRemoval:
				reset = true
				available.delete(block.ToolName)
			}
		}
		if reset {
			baseline = available.values()
			retainedFrom = index + 1
		}
	}
	if retainedFrom == 0 {
		return history
	}
	return ToolHistory{Tools: baseline, Updates: history.Updates[retainedFrom:]}
}

// ProjectToolUpdates constructs provider declarations from session-folded
// history without changing logged active tools (see DSH projectToolUpdates).
// toolUpdate is "" (undeclared), `in-history`, or `addition-only`; history
// may be nil.
func ProjectToolUpdates(messages []Message, tools []ToolSchema, toolUpdate string, history *ToolHistory) ProjectedToolUpdates {
	if toolUpdate == "" {
		// Unsupported routes need immediately available tools and no update messages.
		immediate, toolsChanged := tools, false
		for _, tool := range tools {
			if tool.DeferLoading {
				toolsChanged = true
				break
			}
		}
		if toolsChanged {
			immediate = make([]ToolSchema, len(tools))
			for i, tool := range tools {
				tool.DeferLoading = false
				immediate[i] = tool
			}
		}
		projected, changed := withoutDeveloperMessages(messages)
		return ProjectedToolUpdates{Messages: projected, Tools: immediate, MessagesChanged: changed, ToolsChanged: toolsChanged}
	}
	if history == nil {
		// Current schemas alone cannot resolve definitions referenced by past updates.
		projected, changed := withoutDeveloperMessages(messages)
		return ProjectedToolUpdates{Messages: projected, Tools: tools, MessagesChanged: changed}
	}
	updates := map[MessageID][]ContentBlock{}
	for _, message := range messages {
		if message.Role == RoleDeveloper {
			updates[message.ID] = message.Content
		}
	}
	for _, update := range history.Updates {
		if _, ok := updates[update.MessageID]; !ok {
			// An auxiliary prefix may omit updates needed to activate historical declarations.
			projected, changed := withoutDeveloperMessages(messages)
			return ProjectedToolUpdates{Messages: projected, Tools: tools, MessagesChanged: changed}
		}
	}

	projectedHistory := *history
	if toolUpdate == ToolUpdateAdditionOnly {
		projectedHistory = rebaseAdditionOnlyHistory(*history, updates)
	}
	declarations := toolDeclarations(projectedHistory)
	updateIDs := map[MessageID]bool{}
	for _, update := range history.Updates {
		updateIDs[update.MessageID] = true
	}
	retainedUpdateIDs := map[MessageID]bool{}
	for _, update := range projectedHistory.Updates {
		retainedUpdateIDs[update.MessageID] = true
	}
	// Deferred baseline tools still need their first addition to become available.
	offered := map[string]bool{}
	for _, tool := range projectedHistory.Tools {
		if !tool.DeferLoading {
			offered[tool.Name] = true
		}
	}
	projectedMessages := make([]Message, 0, len(messages))
	unchanged := true
	for _, message := range messages {
		if message.Role != RoleDeveloper {
			projectedMessages = append(projectedMessages, message)
			continue
		}
		// Earlier declaration series do not govern the current tool set.
		if !updateIDs[message.ID] {
			unchanged = false
			continue
		}
		content := make([]ContentBlock, 0, len(message.Content))
		for _, block := range message.Content {
			keep := true
			switch block.Type {
			case BlockToolAddition:
				_, declared := declarations.tools[block.ToolName]
				if !retainedUpdateIDs[message.ID] || !declared || offered[block.ToolName] {
					keep = false
				} else {
					offered[block.ToolName] = true
				}
			case BlockToolRemoval:
				// Addition-only routes cannot deactivate a tool through history.
				if toolUpdate != ToolUpdateInHistory {
					keep = false
				} else {
					keep = offered[block.ToolName]
					delete(offered, block.ToolName)
				}
			}
			if keep {
				content = append(content, block)
			}
		}
		if len(content) == 0 {
			unchanged = false
			continue
		}
		if len(content) == len(message.Content) {
			projectedMessages = append(projectedMessages, message)
		} else {
			unchanged = false
			message.Content = content
			projectedMessages = append(projectedMessages, message)
		}
	}
	result := ProjectedToolUpdates{Tools: declarations.values(), ToolsChanged: true}
	if unchanged {
		result.Messages = messages
	} else {
		result.Messages, result.MessagesChanged = projectedMessages, true
	}
	return result
}
