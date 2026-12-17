package assistant

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// maxInvalidInputBytes 是保存非法工具参数原始文本的字节上限（超过时截断并加 "…"）。
const maxInvalidInputBytes = 2000

// toolInput 校验模型给出的工具调用参数（流式拼接后的文本，第 14.3.2 节）：合法的 JSON 对象原样返回；空串视为 {}；
// 尾部只多出括号、引号、反斜杠或空白时去掉后再校验（宽松修复，结果必须是合法 JSON 对象才使用）。其余情况返回 {}，
// 并给出原始文本（过长时截断）与中文解析错误说明——该调用不执行，错误回传给模型要求重新调用。
func toolInput(raw string) (input json.RawMessage, invalid, errMsg string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return json.RawMessage(`{}`), "", ""
	}
	if isJSONObject(s) {
		return json.RawMessage(s), "", ""
	}
	if fixed, ok := trimTrailingJunk(s); ok {
		return json.RawMessage(fixed), "", ""
	}
	invalid = raw
	if len(invalid) > maxInvalidInputBytes {
		invalid = truncateUTF8(invalid, maxInvalidInputBytes) + "…"
	}
	return json.RawMessage(`{}`), invalid, describeJSONError(s)
}

func isJSONObject(s string) bool {
	return strings.HasPrefix(s, "{") && json.Valid([]byte(s))
}

// trimTrailingJunk 读出第一个 JSON 值：是对象且其后只剩括号、引号、反斜杠、反引号与空白时返回该对象。
// 其后还有其他内容（例如相连的第二个对象、说明文字）时不修复——无法确定模型的本意。
func trimTrailingJunk(s string) (string, bool) {
	dec := json.NewDecoder(strings.NewReader(s))
	var v json.RawMessage
	if err := dec.Decode(&v); err != nil {
		return "", false
	}
	rest := s[dec.InputOffset():]
	if strings.Trim(rest, " \t\r\n}]\"'`\\") != "" {
		return "", false
	}
	obj := strings.TrimSpace(string(v))
	if !isJSONObject(obj) {
		return "", false
	}
	return obj, true
}

// describeJSONError 说明 s 为什么不是合法的 JSON 对象：解析错误给出字节位置与该处附近的片段。
func describeJSONError(s string) string {
	var v any
	err := json.Unmarshal([]byte(s), &v)
	if err == nil {
		return "参数应为 JSON 对象（{…}），实际是 " + jsonKind(v)
	}
	var se *json.SyntaxError
	if errors.As(err, &se) {
		off := int(se.Offset)
		return fmt.Sprintf("参数不是合法的 JSON：第 %d 字节附近%s：%v", off, nearby(s, off), err)
	}
	return fmt.Sprintf("参数不是合法的 JSON：%v", err)
}

// nearby 返回 off 附近的片段（前后各约 40 字节）。
func nearby(s string, off int) string {
	off = min(max(off, 0), len(s))
	from, to := max(0, off-40), min(len(s), off+40)
	for from > 0 && !utf8.RuneStart(s[from]) {
		from--
	}
	for to < len(s) && !utf8.RuneStart(s[to]) {
		to++
	}
	var b bytes.Buffer
	b.WriteString("（")
	if from > 0 {
		b.WriteString("…")
	}
	b.WriteString(s[from:to])
	if to < len(s) {
		b.WriteString("…")
	}
	b.WriteString("）")
	return b.String()
}

func jsonKind(v any) string {
	switch v.(type) {
	case []any:
		return "数组"
	case string:
		return "字符串"
	case float64:
		return "数字"
	case bool:
		return "布尔值"
	case nil:
		return "null"
	}
	return "其他值"
}

// safeMessages 保证待保存的消息都能编码为 JSON（第 14.3.2 节）：工具调用的 input 不是合法 JSON 时改为 {} 并附原始文本，
// opaque 块的原始内容不是合法 JSON 时丢弃。正常情况下提供方解析时已校验，这里是保存前的兜底。
func safeMessages(msgs []Message) []Message {
	for i := range msgs {
		for j := range msgs[i].Content {
			b := &msgs[i].Content[j]
			if len(b.Input) > 0 && !json.Valid(b.Input) {
				input, bad, msg := toolInput(string(b.Input))
				b.Input = input
				if msg != "" && b.InputError == "" {
					b.InvalidInput, b.InputError = bad, msg
				}
			}
			if len(b.Raw) > 0 && !json.Valid(b.Raw) {
				b.Raw = nil
			}
		}
	}
	return msgs
}
