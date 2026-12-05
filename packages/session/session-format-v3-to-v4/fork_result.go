// Port of DSH packages/session/session-format-v3-to-v4/src/fork-result.ts.
//
// Native V4 fork-result identity and not-started error validation.

package sessionformatv3tov4

import (
	"strings"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// AssertV4ForkResult validates fork-generated not-started results without
// changing their identity or text. Append results carry their own sequence;
// replacement results retain an earlier identity.
func AssertV4ForkResult(row sf.Value) error {
	r, ok := sf.AsObject(row)
	if !ok || r.At("type") != "tool/result" {
		return nil
	}
	data, ok := sf.AsObject(r.At("data"))
	if !ok {
		return nil
	}
	errorValue, errOK := sf.AsObject(data.At("error"))
	message, msgOK := sf.AsObject(data.At("message"))
	if !errOK || errorValue.At("code") != "TOOL_NOT_STARTED" || !msgOK {
		return nil
	}
	id, ok := message.At("id").(string)
	if !ok || !strings.HasPrefix(id, "forked-tool-result-") {
		return nil
	}
	source, sourceIsObj := sf.AsObject(message.At("source"))
	var callID sf.Value = sf.Undefined
	if sourceIsObj {
		callID = source.At("callId")
	}
	prefix := "forked-tool-result-" + jsString(callID) + "-"
	suffix := ""
	if len(id) > len(prefix) {
		suffix = id[len(prefix):]
	}
	operation := r.At("surfaceOp")
	opObj, opIsObj := sf.AsObject(operation)
	replacement := opIsObj && opObj.At("op") == "replace"
	var text *sf.Object
	if content, ok := sf.AsArray(message.At("content")); ok && len(content) == 1 {
		text, _ = sf.AsObject(content[0])
	}
	sourceEventSeqs := r.At("sourceEventSeqs")
	invalid := func() bool {
		if sf.TypeOf(callID) != "string" || !strings.HasPrefix(id, prefix) {
			return true
		}
		sequence, ok := safeDecimal(suffix)
		if !ok {
			return true
		}
		if replacement {
			seq, isNum := r.At("seq").(float64)
			if !isNum || sequence >= seq {
				return true
			}
		} else if !sf.StrictEqual(sequence, r.At("seq")) {
			return true
		}
		if errorValue.At("name") != "ToolNotStartedError" {
			return true
		}
		if !replacement && (!sf.IsUndefined(sourceEventSeqs) || operation != "append") {
			return true
		}
		if replacement {
			seqs, ok := sf.AsArray(sourceEventSeqs)
			if !ok || len(seqs) != 1 || !sf.StrictEqual(seqs[0], sequence) {
				return true
			}
		}
		if message.At("role") != "tool" || message.At("isError") != true || !sf.StrictEqual(message.At("toolCallId"), callID) {
			return true
		}
		if !sourceIsObj || source.At("kind") != "tool" {
			return true
		}
		return text == nil || text.At("type") != "text" || sf.TypeOf(text.At("text")) != "string"
	}
	if invalid() {
		return sf.Errorf("invalid V4 not-started fork result")
	}
	return nil
}
