// Port of DSH packages/experimental/deepseek-chat-import/src/conversation.ts.
//
// Conversion of one exported DeepSeek conversation tree into the seed log of
// one DSH Session.
//
// The message named by `current_message_id` selects the imported branch, with
// the greatest message id as the fallback. Each USER message opens a turn; a
// finished ASSISTANT reply becomes one or more steps whose web searches and
// opened pages replay as `web_search` and `web_fetch` calls. A question whose
// reply was withdrawn by content filtering is left out with its reply. Other
// unfinished, templated, empty, or missing replies end their turn with an
// error and never enter model history.
//
// Event payloads are built as order-preserving JSON objects in the member
// order of the DSH object literals, so the stored log matches DSH's bytes.

package deepseekchatimport

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"strings"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessiontitle "github.com/zeokeel/zeokeel/packages/session/session-title"
	toolweb "github.com/zeokeel/zeokeel/packages/web/tool-web"
	"github.com/zeokeel/zeokeel/packages/web/web"
)

// ImportedModelProvider and ImportedModelModel are the provider and model
// recorded on every imported assistant message (DSH IMPORTED_MODEL_SOURCE).
const (
	ImportedModelProvider = "deepseek-chat-export"
	ImportedModelModel    = "deepseek-chat-export"
)

// fetchOutputChars is the character cap passed to the `web_fetch`
// formatter; imported page bodies are short notices.
const fetchOutputChars = 4_000

// syntheticFileIDPrefix is hashed with the export file id into the
// attachment id of a synthetic file reference.
const syntheticFileIDPrefix = "deepseek-chat-export:"

// unfinishedStatusCodes are the error codes of the export statuses that end a
// reply unfinished; any other status uses `DEEPSEEK_EXPORT_UNFINISHED_REPLY`.
var unfinishedStatusCodes = map[string]string{
	"FAILED":                  "DEEPSEEK_EXPORT_FAILED",
	"TIMEOUT":                 "DEEPSEEK_EXPORT_TIMEOUT",
	"CONTEXT_LENGTH_EXCEEDED": "DEEPSEEK_EXPORT_CONTEXT_LENGTH_EXCEEDED",
	"INCOMPLETE":              "DEEPSEEK_EXPORT_INCOMPLETE",
	"WIP":                     "DEEPSEEK_EXPORT_WIP",
}

// ExportConversationError is a conversation file that cannot be imported; the
// message names the defect.
type ExportConversationError struct {
	Message string
	Cause   error
}

// Error implements error.
func (e *ExportConversationError) Error() string { return e.Message }

// Unwrap returns the underlying cause.
func (e *ExportConversationError) Unwrap() error { return e.Cause }

// Name is DSH's `error.name`.
func (e *ExportConversationError) Name() string { return "ExportConversationError" }

func conversationError(format string, args ...any) *ExportConversationError {
	return &ExportConversationError{Message: fmt.Sprintf(format, args...)}
}

// ConvertConversationOptions are the inputs that make conversion
// deterministic and pure.
type ConvertConversationOptions struct {
	// CreateID mints one unique id for each message and tool call.
	CreateID func() string
	// MaxTitleBytes is the largest UTF-8 size of the imported title; longer
	// titles are truncated after whitespace is collapsed.
	MaxTitleBytes int
	// Images are saved images keyed by export file id; image files without an
	// entry become synthetic file cards.
	Images map[string]attachment.ImageAttachmentRef
}

// ConvertedConversation is one converted conversation.
type ConvertedConversation struct {
	// Title is the normalized original title, nil when it is absent or
	// normalizes to empty.
	Title *string
	// CreatedAt is the epoch milliseconds of the first event, used as the
	// Session creation time.
	CreatedAt int64
	// Events are the seed events contiguous from seq 0, without a
	// `session/end-seed` marker.
	Events []session.SessionEvent
}

type replyStep struct {
	content   []sf.Value
	calls     []pendingCall
	elapsedMs int64
	// stage is the `stage_id` of the tool fragments in this step; nil while
	// it holds none.
	stage *int64
}

type pendingCall struct {
	id        string
	name      string
	arguments string
	result    []sf.Value
	isError   bool
	// meta is nil when absent.
	meta sf.Value
}

// SelectBranch selects the imported branch of one conversation tree: the path
// from the root to the message named by `current_message_id`, or to the
// message with the greatest id when that field is absent, null, or names no
// message. A child always has a greater id than its parent, so the fallback is
// a leaf. It fails with *ExportConversationError for an empty tree, duplicate
// ids, a missing parent, or a cycle.
func SelectBranch(file *ExportSessionFile) ([]ExportMessage, error) {
	byID := make(map[int64]ExportMessage, len(file.Messages))
	var newest *ExportMessage
	for index := range file.Messages {
		message := file.Messages[index]
		if _, seen := byID[message.ID]; seen {
			return nil, conversationError("duplicate message id %d", message.ID)
		}
		byID[message.ID] = message
		if newest == nil || message.ID > newest.ID {
			newest = &file.Messages[index]
		}
	}
	if newest == nil {
		return nil, conversationError("conversation has no messages")
	}
	message := *newest
	if current := file.CurrentMessageID; current != nil {
		if selected, ok := byID[*current]; ok {
			message = selected
		}
	}
	var chain []ExportMessage
	for {
		if len(chain) == len(byID) {
			return nil, conversationError("message %d is part of a parent cycle", message.ID)
		}
		chain = append(chain, message)
		if message.ParentID == nil {
			for left, right := 0, len(chain)-1; left < right; left, right = left+1, right-1 {
				chain[left], chain[right] = chain[right], chain[left]
			}
			return chain, nil
		}
		parent, ok := byID[*message.ParentID]
		if !ok {
			return nil, conversationError("message parent %d does not exist", *message.ParentID)
		}
		message = parent
	}
}

// MessageTime reads the time of a message as epoch milliseconds; it fails
// with *ExportConversationError when the timestamp is invalid.
func MessageTime(message ExportMessage) (int64, error) {
	time, ok := ParseExportTime(message.InsertedAt)
	if !ok {
		return 0, conversationError("message %d has an invalid inserted_at", message.ID)
	}
	return time, nil
}

// ConvertConversation converts one conversation into the seed log of a DSH
// Session. It fails with *ExportConversationError when the tree, a timestamp,
// or a mapped fragment is invalid, or no turn remains.
func ConvertConversation(file *ExportSessionFile, options ConvertConversationOptions) (*ConvertedConversation, error) {
	chain, err := SelectBranch(file)
	if err != nil {
		return nil, err
	}
	log := &logBuilder{options: options}
	normalized := ""
	if file.Title != nil {
		if normalized, err = sessiontitle.NormalizeSessionTitle(*file.Title, options.MaxTitleBytes); err != nil {
			return nil, err
		}
	}
	var title *string
	if normalized != "" {
		title = &normalized
	}
	turn, withdrawn := 0, 0
	for index := 0; index < len(chain); index++ {
		user := chain[index]
		// An ASSISTANT message without a preceding USER message has no turn to join.
		if user.Role != "USER" {
			continue
		}
		var reply *ExportMessage
		if index+1 < len(chain) && chain[index+1].Role == "ASSISTANT" {
			reply = &chain[index+1]
			index++
		}
		if reply != nil && reply.Status == "CONTENT_FILTER" {
			withdrawn++
			continue
		}
		turn++
		if err := log.turn(turn, user, reply); err != nil {
			return nil, err
		}
		if turn == 1 && title != nil {
			log.add("session/title", sf.NewObject("title", *title, "messageSeqs", []sf.Value{}, "source", sf.NewObject("kind", "user")), nil, nil)
		}
	}
	if turn == 0 {
		if withdrawn == 0 {
			return nil, conversationError("conversation has no user message")
		}
		return nil, conversationError("every question of the conversation was withdrawn by content filtering")
	}
	return &ConvertedConversation{Title: title, CreatedAt: log.events[0].Time, Events: log.events}, nil
}

// logBuilder accumulates seed events with contiguous seqs and non-decreasing
// times.
type logBuilder struct {
	options ConvertConversationOptions
	events  []session.SessionEvent
	time    int64
}

func (l *logBuilder) add(eventType string, data sf.Value, surface *session.SurfaceOp, sources []session.SessionSeq) session.SessionSeq {
	seq := session.SessionSeq(len(l.events))
	l.events = append(l.events, session.SessionEvent{
		Type: eventType, Seq: seq, Time: l.time, Data: data, SurfaceOp: surface, SourceEventSeqs: sources,
	})
	return seq
}

func appendOp() *session.SurfaceOp {
	op := session.AppendOp
	return &op
}

func (l *logBuilder) at(time int64) { l.time = max(l.time, time) }

func (l *logBuilder) id() string { return l.options.CreateID() }

func (l *logBuilder) turn(turn int, user ExportMessage, reply *ExportMessage) error {
	userTime, err := MessageTime(user)
	if err != nil {
		return err
	}
	l.at(userTime)
	l.add("turn/start", sf.NewObject("turn", turn), nil, nil)
	step := 1
	l.add("step/start", sf.NewObject("turn", turn, "step", step), nil, nil)
	if turn == 1 {
		// An empty system head holds surface node 0, so a resumed Agent replaces it with the real prompt
		// instead of appending a system message after the imported history, which the stored format rejects.
		head := sf.NewObject("id", l.id(), "role", "system", "content", []sf.Value{}, "source", sf.NewObject("kind", "system-prompt"))
		l.add("system/message", sf.NewObject("turn", turn, "step", step, "message", head), appendOp(), nil)
	}
	userMessage, err := l.userMessage(user)
	if err != nil {
		return err
	}
	l.add("user/message", userMessage, appendOp(), nil)
	if reply == nil {
		l.closeTurn(turn, step, failureReason("DEEPSEEK_EXPORT_NO_REPLY", "The export contains no reply to this message."))
		return nil
	}
	replyTime, err := MessageTime(*reply)
	if err != nil {
		return err
	}
	l.at(replyTime)
	steps, template, err := l.replySteps(*reply)
	if err != nil {
		return err
	}
	if excluded := excludedReply(*reply, template, len(steps)); excluded != nil {
		l.closeTurn(turn, step, sf.NewObject("kind", "error", "error", excluded))
		return nil
	}
	for position, current := range steps {
		if position > 0 {
			step++
			l.add("step/start", sf.NewObject("turn", turn, "step", step), nil, nil)
		}
		l.time += current.elapsedMs
		content := append([]sf.Value{}, current.content...)
		for _, call := range current.calls {
			content = append(content, toolCallBlock(call.id, call.name, call.arguments))
		}
		l.add("assistant/message", sf.NewObject("turn", turn, "step", step, "message", assistantMessage(l.id(), content), "stream", []sf.Value{}), appendOp(), nil)
		callSeqs := make([]session.SessionSeq, len(current.calls))
		for index, call := range current.calls {
			callSeqs[index] = l.add("tool/call", sf.NewObject("turn", turn, "step", step, "callId", call.id, "name", call.name, "arguments", call.arguments), nil, nil)
		}
		for index, call := range current.calls {
			data := sf.NewObject("turn", turn, "step", step, "message", toolResult(l.id(), call))
			if call.meta != nil {
				data.Set("meta", call.meta)
			}
			l.add("tool/result", data, appendOp(), []session.SessionSeq{callSeqs[index]})
		}
		if position < len(steps)-1 {
			l.add("step/end", sf.NewObject("turn", turn, "step", step), nil, nil)
		}
	}
	l.closeTurn(turn, step, sf.NewObject("kind", "completed"))
	return nil
}

func (l *logBuilder) closeTurn(turn, step int, reason *sf.Object) {
	l.add("step/end", sf.NewObject("turn", turn, "step", step), nil, nil)
	l.add("turn/end", sf.NewObject("turn", turn, "reason", reason), nil, nil)
}

func (l *logBuilder) userMessage(message ExportMessage) (*sf.Object, error) {
	fragments, err := fragmentsOf(message)
	if err != nil {
		return nil, err
	}
	attachments := []sf.Value{}
	lines := []string{}
	for _, fragment := range fragments {
		switch fragment.Type {
		case "REQUEST":
			lines = append(lines, fragment.Content)
		case "FILE":
			for _, file := range fragment.Files {
				var image *attachment.ImageAttachmentRef
				if file.IsImage {
					if ref, ok := l.options.Images[file.ID]; ok {
						image = &ref
					}
				}
				if image == nil {
					attachments = append(attachments, sf.NewObject("type", "file", "attachment", syntheticFileRef(file)))
				} else {
					attachments = append(attachments, sf.NewObject("type", "image", "attachment", jsonValue(*image)))
				}
			}
		}
	}
	text := strings.Join(lines, "\n")
	// A user message without any content keeps one empty text block: the row
	// renders, and the request assembly drops it like any empty user message.
	var content []sf.Value
	switch {
	case jsTrim(text) != "":
		content = append(attachments, textBlock("text", text))
	case len(attachments) > 0:
		content = attachments
	default:
		content = []sf.Value{textBlock("text", "")}
	}
	return sf.NewObject("id", l.id(), "role", "user", "content", content, "source", sf.NewObject("kind", "user")), nil
}

// replySteps splits one reply into steps. A tool fragment that carries a
// `stage_id` starts a new step when it differs from the stage of the open
// step; a step opened by text adopts the first stage it sees. Text after a
// tool call starts a new step. Also reports the first server template.
func (l *logBuilder) replySteps(reply ExportMessage) ([]*replyStep, *string, error) {
	fragments, err := fragmentsOf(reply)
	if err != nil {
		return nil, nil, err
	}
	var steps []*replyStep
	var template *string
	current := &replyStep{}
	pushStep := func() {
		if len(current.content) == 0 && len(current.calls) == 0 {
			return
		}
		steps = append(steps, current)
		current = &replyStep{}
	}
	appendContent := func(block sf.Value) {
		if len(current.calls) > 0 {
			pushStep()
		}
		current.content = append(current.content, block)
	}
	// Only calls carry a stage, so a step with a stage always holds a call and
	// a stage change never strands text in a call-less step that is not last.
	appendCall := func(call pendingCall, stage *int64) {
		if stage != nil {
			if current.stage != nil && *stage != *current.stage {
				pushStep()
			}
			current.stage = stage
		}
		current.calls = append(current.calls, call)
	}
	for _, fragment := range fragments {
		switch fragment.Type {
		case "THINK":
			if fragment.Content != "" {
				appendContent(textBlock("reasoning", fragment.Content))
			}
			elapsed := 0.0
			if fragment.ElapsedSecs != nil {
				elapsed = *fragment.ElapsedSecs
			}
			current.elapsedMs += int64(math.Floor(elapsed*1000 + 0.5))
		case "RESPONSE":
			if fragment.Content != "" {
				appendContent(textBlock("text", fragment.Content))
			}
		case "TOOL_SEARCH":
			// An unfinished search is incomplete and replays as nothing.
			if fragment.HasStatus && fragment.Status == "WIP" {
				break
			}
			if call, ok := searchCall(l.id(), fragment); ok {
				appendCall(call, fragment.StageID)
			}
		case "TOOL_OPEN":
			// A record without an address is a stage marker the export writes
			// beside the real page opens; it names no page and replays as nothing.
			url, ok := nonEmpty(fragment.URL)
			if fragment.Status == "WIP" || !ok {
				break
			}
			appendCall(openCall(l.id(), fragment, url), fragment.StageID)
		case "READ_LINK":
			// The linked pages are the only part of the record the website shows;
			// the body stays a signature that cannot be decrypted without the key.
			if text, ok := linkLines(fragment.LinkResults); ok {
				appendContent(textBlock("text", text))
			}
		case "TEMPLATE_RESPONSE":
			if template == nil {
				content := fragment.Content
				template = &content
			}
			// The website shows none of TOOL_FIND, TOOL_IMAGE_SEARCH,
			// PARTIAL_FILE_READ, TIP, REQUEST, FILE as reply text: a page find, an
			// image search, a partial-read notice, and a tip leave no trace in the
			// imported reply, and the reasoning already carries what the model
			// took from them.
		}
	}
	pushStep()
	return steps, template, nil
}

func fragmentsOf(message ExportMessage) ([]*KnownFragment, error) {
	fragments := []*KnownFragment{}
	for index, envelope := range message.Fragments {
		fragment, err := ParseKnownFragment(envelope)
		if err != nil {
			return nil, &ExportConversationError{
				Message: fmt.Sprintf("message %d fragment %d (%s) is malformed", message.ID, index, envelope.Type), Cause: err,
			}
		}
		if fragment != nil {
			fragments = append(fragments, fragment)
		}
	}
	return fragments, nil
}

// excludedReply is the failure that replaces a reply excluded from model
// history, or nil for an importable reply. A server template outranks the
// status, which outranks an empty reply. Error codes are fixed; only the
// message names an unrecognized status.
func excludedReply(reply ExportMessage, template *string, stepCount int) *sf.Object {
	if template != nil {
		return sf.NewObject("code", "DEEPSEEK_EXPORT_TEMPLATE_RESPONSE", "message", *template)
	}
	if reply.Status != "FINISHED" {
		code, ok := unfinishedStatusCodes[reply.Status]
		if !ok {
			code = "DEEPSEEK_EXPORT_UNFINISHED_REPLY"
		}
		return sf.NewObject("code", code, "message",
			fmt.Sprintf("The original reply ended with status %s and is excluded from the model context.", sf.Stringify(reply.Status)))
	}
	if stepCount == 0 {
		return sf.NewObject("code", "DEEPSEEK_EXPORT_EMPTY_REPLY", "message", "The original reply has no importable content.")
	}
	return nil
}

func failureReason(code, message string) *sf.Object {
	return sf.NewObject("kind", "error", "error", sf.NewObject("code", code, "message", message))
}

// syntheticFileRef is the synthetic reference of one exported file whose
// bytes are not stored: a non-image file, whose body the export never
// carries, or an image that was not stored. The id is deterministic in the
// export file id, so re-importing the same export yields the same reference;
// no attachment object exists for it.
func syntheticFileRef(file ExportFileEntry) *sf.Object {
	digest := sha256.Sum256([]byte(syntheticFileIDPrefix + file.ID))
	return sf.NewObject("attachmentId", "sha256:"+hex.EncodeToString(digest[:]), "name", fileDisplayName(file.FileName), "bytes", float64(file.FileSize))
}

// fileDisplayName is the leaf of an exported file name without control
// characters; `file` when nothing remains.
func fileDisplayName(name string) string {
	leaf := name[max(strings.LastIndex(name, "/"), strings.LastIndex(name, "\\"))+1:]
	clean := jsTrim(strings.Map(func(r rune) rune {
		if r <= 0x1f || r == 0x7f {
			return -1
		}
		return r
	}, leaf))
	if clean == "" {
		return "file"
	}
	return clean
}

// linkLines are the Markdown link lines of one `READ_LINK` record:
// `[title](url)` per result, the URL as its own text when the title is
// missing, the title alone without a URL; a result with neither is skipped.
func linkLines(results []ExportReadLinkResult) (string, bool) {
	lines := []string{}
	for _, result := range results {
		url, hasURL := nonEmpty(result.URL)
		title, hasTitle := nonEmpty(result.Title)
		switch {
		case hasURL && hasTitle:
			lines = append(lines, "["+title+"]("+url+")")
		case hasURL:
			lines = append(lines, "["+url+"]("+url+")")
		case hasTitle:
			lines = append(lines, title)
		}
	}
	if len(lines) == 0 {
		return "", false
	}
	return strings.Join(lines, "\n"), true
}

func textBlock(kind, text string) *sf.Object { return sf.NewObject("type", kind, "text", text) }

func toolCallBlock(id, name, arguments string) *sf.Object {
	return sf.NewObject("type", "tool-call", "id", id, "name", name, "arguments", arguments)
}

func assistantMessage(id string, content []sf.Value) *sf.Object {
	return sf.NewObject("id", id, "role", "assistant", "content", content,
		"source", sf.NewObject("kind", "model", "provider", ImportedModelProvider, "model", ImportedModelModel))
}

func toolResult(id string, call pendingCall) *sf.Object {
	return sf.NewObject("id", id, "role", "tool", "content", call.result, "isError", call.isError,
		"source", sf.NewObject("kind", "tool", "callId", call.id), "toolCallId", call.id)
}

func searchCall(id string, fragment *KnownFragment) (pendingCall, bool) {
	queries := []sf.Value{}
	for _, query := range fragment.Queries {
		if jsTrim(query) != "" {
			queries = append(queries, query)
		}
	}
	call := pendingCall{id: id, name: "web_search", arguments: sf.Stringify(sf.NewObject("queries", queries))}
	// The export separates a failed search from a search that found nothing.
	if fragment.HasStatus && fragment.Status == "FAILED" {
		call.result = []sf.Value{textBlock("text", "Error: the export records this search as failed.")}
		call.isError = true
		return call, true
	}
	if len(queries) == 0 {
		return pendingCall{}, false
	}
	result := web.WebSearchResult{Sources: []web.WebSearchSource{}, Truncated: false}
	for _, source := range fragment.SearchResults {
		entry := web.WebSearchSource{URL: source.URL}
		entry.Title, _ = nonEmpty(source.Title)
		entry.Snippet, _ = nonEmpty(source.Snippet)
		entry.PublishedAt, _ = nonEmpty(source.PublishedAt)
		result.Sources = append(result.Sources, entry)
	}
	call.result = []sf.Value{textBlock("text", toolweb.FormatSearchOutput(result))}
	call.meta = jsonValue(toolweb.SearchMetaFromValue(result))
	return call, true
}

func openCall(id string, fragment *KnownFragment, url string) pendingCall {
	call := pendingCall{id: id, name: "web_fetch", arguments: sf.Stringify(sf.NewObject("url", url))}
	if fragment.Status != "FINISHED" {
		call.result = []sf.Value{textBlock("text", "Error: the page could not be opened.")}
		call.isError = true
		return call
	}
	notice := "The page content is not included in the DeepSeek chat export."
	content := notice
	if title, ok := nonEmpty(fragment.Title); ok {
		content = title + "\n\n" + notice
	}
	value := web.WebFetchResult{URL: url, StatusCode: 200, Truncated: false, Body: web.WebFetchBody{Kind: "text", Content: content}}
	call.result = []sf.Value{textBlock("text", toolweb.FormatFetchOutput(value, fetchOutputChars))}
	call.meta = jsonValue(toolweb.FetchMetaFromValue(value, fetchOutputChars))
	return call
}

// jsonValue snapshots a Go value into the order-preserving JSON model.
func jsonValue(value any) sf.Value {
	converted, ok := session.ToJSONValue(value)
	if !ok {
		panic(fmt.Sprintf("deepseek-chat-import: %T is not a JSON value", value))
	}
	return converted
}

func nonEmpty(value *string) (string, bool) {
	if value == nil || jsTrim(*value) == "" {
		return "", false
	}
	return *value, true
}

// jsTrim is `String.prototype.trim`: JavaScript whitespace and line
// terminators.
func jsTrim(text string) string {
	return strings.TrimFunc(text, isJSWhitespace)
}

func isJSWhitespace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}
