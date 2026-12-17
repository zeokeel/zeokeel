package browser

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// 结果与活动摘要构造
// ---------------------------------------------------------------------------

func mustMarshalJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
}

func buildSuccessResult(value json.RawMessage, typeName, pageURL, title string, tabID int, sha string, durationMS int, at time.Time) json.RawMessage {
	if len(value) == 0 {
		value = json.RawMessage("null")
	}
	return mustMarshalJSON(map[string]any{
		"ok": true, "value": value, "typeName": typeName, "url": pageURL, "title": title,
		"tabId": tabID, "scriptSha256": sha, "durationMs": durationMS, "at": at.UTC().Format(time.RFC3339Nano),
	})
}

func buildErrorResult(code, msg, pageURL string, tabID int, sha string, durationMS int, at time.Time) json.RawMessage {
	return mustMarshalJSON(map[string]any{
		"ok": false,
		"error": map[string]any{
			"code": code, "message": msg, "url": pageURL, "tabId": tabID, "scriptSha256": sha,
		},
		"durationMs": durationMS, "at": at.UTC().Format(time.RFC3339Nano),
	})
}

// summarizeScript 生成 JS 摘要（单行、最多 160 字符），供活动面板显示；完整脚本只进审计。
func summarizeScript(script string) string {
	s := strings.Join(strings.Fields(script), " ")
	const maxRunes = 160
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes]) + "…"
}

// truncateActivityResult 在活动条目中截断过大的结果（完整结果保留在审计里）。
func truncateActivityResult(raw json.RawMessage, limit int) json.RawMessage {
	if limit <= 0 {
		limit = defaultMaxActivityBytes
	}
	if len(raw) <= limit {
		return raw
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) == nil {
		if v, ok := m["value"]; ok {
			m["value"] = mustMarshalJSON(truncateText(string(v), 256))
			m["truncated"] = json.RawMessage("true")
		}
		if e, ok := m["error"]; ok {
			var em map[string]json.RawMessage
			if json.Unmarshal(e, &em) == nil {
				if msg, ok := em["message"]; ok {
					var str string
					if json.Unmarshal(msg, &str) == nil {
						em["message"] = mustMarshalJSON(truncateText(str, 256))
					}
				}
				if b, err := json.Marshal(em); err == nil {
					m["error"] = b
				}
			}
		}
		if b, err := json.Marshal(m); err == nil && len(b) <= limit {
			return b
		}
	}
	preview := truncateText(string(raw), limit-128)
	if preview == "" {
		preview = "…"
	}
	return mustMarshalJSON(map[string]any{"truncated": true, "preview": preview})
}

// truncateText 截断到 maxBytes 个字节以内且保持合法 UTF-8，末尾加省略号。
func truncateText(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// verifyTokenHash 以常量时间比较 token 哈希。
func verifyTokenHash(token string, want [32]byte) bool {
	got := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(got[:], want[:]) == 1
}
