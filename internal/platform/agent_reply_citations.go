package platform

import (
	"encoding/json"
	"net/url"
	"strings"
)

// 回复引用（ADR-481，补 ADR-477 "逐句引用暂不保留"）：模型自带搜索的回复文本块带 citations（Anthropic 响应格式），
// 原样保存在检查点里并回传；assistant_message 事件附带整理后的来源链接 citations [{url, title}]，界面显示在回复下方。

// maxAgentReplyCitations 是一条回复显示的来源上限。
const maxAgentReplyCitations = 10

// agentReplyCitations 按出现顺序、按网址去重整理文本块中的网页引用；只取 http(s) 地址，没有标题时用主机名。没有时返回 nil。
func agentReplyCitations(blocks []AgentContentBlock) []map[string]any {
	var out []map[string]any
	seen := map[string]bool{}
	for _, b := range blocks {
		if b.Type != AgentBlockText || len(b.Citations) == 0 {
			continue
		}
		var cites []struct {
			Type  string `json:"type"`
			URL   string `json:"url"`
			Title string `json:"title"`
		}
		if json.Unmarshal(b.Citations, &cites) != nil {
			continue
		}
		for _, c := range cites {
			if c.Type != "web_search_result_location" {
				continue
			}
			u, err := url.Parse(strings.TrimSpace(c.URL))
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				continue
			}
			key := u.String()
			if seen[key] {
				continue
			}
			seen[key] = true
			title := truncateAgentRunes(strings.TrimSpace(c.Title), 200)
			if title == "" {
				title = u.Hostname()
			}
			out = append(out, map[string]any{"url": key, "title": title})
			if len(out) >= maxAgentReplyCitations {
				return out
			}
		}
	}
	return out
}
