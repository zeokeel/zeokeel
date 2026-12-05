// Port of DSH packages/session/session-format-v3-to-v4/tests/system-message.spec.ts.

package sessionformatv3tov4_test

import (
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func systemFieldsHeader() *sf.Object {
	return o(`{"type":"session","version":4,"id":"system-fields","createdAt":1,"delegationDepth":0,"isSeeded":false}`)
}

// systemFieldsSource is the system-prompt source produced by migrating a V3 plugin wrapper.
var systemFieldsSource = func() sf.Value {
	migrated := must(restoreRows(createSessionFormatCatalogWithChildren([]sf.Value{}), systemFieldsHeader().With("version", 3), strictCurrent,
		j(`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`),
		j(`{"type":"step/start","seq":1,"time":1,"data":{"turn":1,"step":1}}`),
		j(`{"type":"system/message","seq":2,"time":1,"surfaceOp":"append","data":{"turn":1,"step":1,"message":{
			"id":"system","role":"system","source":{"kind":"plugin","plugin":"@deepseek-ai/dsh-system-prompt"},"content":[]}}}`),
	))
	return migrated.Events[2].At("data").(*sf.Object).At("message").(*sf.Object).At("source")
}()

var systemAttachment = o(`{"attachmentId":"sha256:image","mediaType":"image/png","bytes":1,"width":1,"height":1}`)

func systemMessage(content sf.Value) *sf.Object {
	return sf.NewObject("id", "system", "role", "system", "source", systemFieldsSource, "content", content)
}

func systemRow(data sf.Value) sf.Event {
	return sf.NewObject("type", "system/message", "seq", 2, "time", 1, "surfaceOp", "append", "data", data)
}

func systemRestored(data sf.Value) (*sf.Artifact, error) {
	read, err := sessionFormatCatalog.CreateRestore(systemFieldsHeader(), strictCurrent)
	if err != nil {
		return nil, err
	}
	for _, event := range []sf.Value{j(`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`), j(`{"type":"step/start","seq":1,"time":1,"data":{"turn":1,"step":1}}`), systemRow(data)} {
		encoded, err := encodeRoundTrip(sessionFormatCatalog, event)
		if err != nil {
			return nil, err
		}
		if err := read.DecodeRow(encoded); err != nil {
			return nil, err
		}
	}
	return read.Finish()
}

func TestNativeSystemMessageFields(t *testing.T) {
	t.Run("preserves required fields and extra JSON on known and extensible block types", func(t *testing.T) {
		content := sf.Arr(
			j(`{"type":"text","text":"","extension":{"keep":true}}`), j(`{"type":"reasoning","text":"reasoning"}`),
			j(`{"type":"tool-call","id":"call","name":"read","arguments":"{}"}`), j(`{"type":"file","extension":true}`),
			sf.NewObject("type", "image", "attachment", systemAttachment),
			sf.NewObject("type", "image", "attachment", systemAttachment.With("name", "name", "originalDimensions", o(`{"width":1,"height":2}`), "extension", true)),
		)
		data := sf.NewObject("turn", 1, "step", 1, "message", systemMessage(content), "extra", true)
		expectEqual(t, must(systemRestored(data)).Events[2].At("data"), data)
	})

	t.Run("rejects malformed fields before a recoverable scanner can discard the row", func(t *testing.T) {
		contents := []sf.Value{
			nil, j(`[null]`), j(`[{}]`), j(`[{"type":""}]`), j(`[{"type":"text","text":1}]`), j(`[{"type":"tool-call","id":""}]`),
			j(`[{"type":"tool-call","id":"id","name":""}]`), j(`[{"type":"tool-call","id":"id","name":"name","arguments":null}]`),
			j(`[{"type":"tool-result","toolCallId":"call","content":[]}]`),
		}
		for _, value := range []sf.Value{nil, systemAttachment.With("mediaType", "text/plain"), systemAttachment.With("attachmentId", ""),
			systemAttachment.With("bytes", -1), systemAttachment.With("width", 0), systemAttachment.With("height", 0),
			systemAttachment.With("name", 1), systemAttachment.With("originalDimensions", nil),
			systemAttachment.With("originalDimensions", o(`{"width":0,"height":1}`)), systemAttachment.With("originalDimensions", o(`{"width":1,"height":0}`))} {
			contents = append(contents, sf.Arr(sf.NewObject("type", "image", "attachment", value)))
		}
		invalid := []sf.Value{nil, j(`{"turn":0,"step":1}`), j(`{"turn":1,"step":0}`), j(`{"turn":1,"step":1,"message":null}`)}
		messages := []sf.Value{systemMessage(sf.Arr()).With("id", ""), systemMessage(sf.Arr()).With("role", "user")}
		for _, c := range contents {
			messages = append(messages, systemMessage(c))
		}
		for _, m := range messages {
			invalid = append(invalid, sf.NewObject("turn", 1, "step", 1, "message", m))
		}
		for _, data := range invalid {
			_, err := systemRestored(data)
			expectAnyError(t, err)
			read, output := recoverableAfterNull(t, systemFieldsHeader())
			expectAnyError(t, read.DecodeRow(systemRow(data), output))
		}
	})
}
