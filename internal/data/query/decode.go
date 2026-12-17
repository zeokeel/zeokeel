package query

import (
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/data/model"
)

// Page 是查询结果（第 7.2.3 节）。
type Page struct {
	Items      []map[string]any `json:"items"`
	NextCursor string           `json:"nextCursor,omitempty"`
	HasMore    bool             `json:"hasMore"`
}

// Collect 读取结果集并解码（第 7.3 节第 5 步：PG 值 → JSON 表示）。
func (p *Plan) Collect(rows pgx.Rows) (*Page, error) {
	defer rows.Close()
	var raw [][]any
	for rows.Next() {
		dest := make([]any, len(p.cols))
		vals := make([]any, len(p.cols))
		for i, c := range p.cols {
			if c.kind == colVisible || c.kind == colOK {
				var b bool
				dest[i] = &b
			} else {
				var b []byte
				dest[i] = &b
			}
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, fmt.Errorf("读取查询结果: %w", err)
		}
		for i, d := range dest {
			switch v := d.(type) {
			case *bool:
				vals[i] = *v
			case *[]byte:
				if *v != nil {
					vals[i] = *v
				}
			}
		}
		raw = append(raw, vals)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("读取查询结果: %w", err)
	}
	return p.decodeRows(raw)
}

// decodeRows 把每行的列值（jsonb 为 []byte 或 nil，布尔列为 bool）转换为记录。
func (p *Plan) decodeRows(raw [][]any) (*Page, error) {
	page := &Page{Items: []map[string]any{}}
	if p.list && len(raw) > p.limit {
		page.HasMore = true
		raw = raw[:p.limit]
	}
	var lastKeys []json.RawMessage
	for _, r := range raw {
		item := map[string]any{}
		titles := map[string]any{}
		forbiddenRef := map[string]bool{}
		var keys []json.RawMessage
		var truncated []string
		for i, c := range p.cols {
			switch c.kind {
			case colValue:
				b, _ := r[i].([]byte)
				if b == nil {
					continue
				}
				v, err := decodeValue(b)
				if err != nil {
					return nil, fmt.Errorf("解码字段 %s: %w", c.name(), err)
				}
				if c.field.Encrypted {
					if v = openField(c.field, v); v == nil {
						continue
					}
				}
				v = jsonRepr(c.field, v)
				if s, ok := v.(string); ok && p.list && c.field.Type.IsLongText() {
					if rs := []rune(s); len(rs) > truncateRunes {
						v = string(rs[:truncateRunes])
						truncated = append(truncated, c.name())
					}
				}
				item[c.name()] = v
			case colVisible:
				if vis, _ := r[i].(bool); !vis {
					delete(item, c.name())
					truncated = without(truncated, c.name())
				}
			case colTitle:
				if b, _ := r[i].([]byte); b != nil {
					v, err := decodeValue(b)
					if err != nil {
						return nil, err
					}
					titles[c.field.Name] = v
				}
			case colOK:
				if ok, _ := r[i].(bool); !ok || c.forbidden {
					forbiddenRef[c.field.Name] = true
				}
			case colKey:
				b, _ := r[i].([]byte)
				if b == nil {
					b = []byte("null")
				}
				keys = append(keys, json.RawMessage(b))
			}
		}
		for name := range p.expanded {
			id, ok := item[name]
			if !ok {
				continue
			}
			// 无权读的目标记录与不可读、为空的标题都省略 title（第 10.4.4 节：无权读的字段省略，不返回 null）。
			ref := map[string]any{"id": id}
			if forbiddenRef[name] {
				ref["_forbidden"] = true
			} else if t, ok := titles[name]; ok && t != nil {
				ref["title"] = t
			}
			item[name] = ref
		}
		if len(truncated) > 0 {
			item["_truncated"] = truncated
		}
		page.Items = append(page.Items, item)
		lastKeys = keys
	}
	if page.HasMore && len(page.Items) > 0 {
		last := page.Items[len(page.Items)-1]
		id, _ := last["id"].(string)
		tok, err := encodeCursor(p.signer, &cursor{Sort: p.digest, Values: nonNil(lastKeys), ID: id})
		if err != nil {
			return nil, fmt.Errorf("编码游标: %w", err)
		}
		page.NextCursor = tok
	}
	return page, nil
}

// name 返回列在结果中的键。
func (c outCol) name() string {
	if c.key != "" {
		return c.key
	}
	return c.field.Name
}

func nonNil(v []json.RawMessage) []json.RawMessage {
	if v == nil {
		return []json.RawMessage{}
	}
	return v
}

func without(s []string, x string) []string {
	out := s[:0]
	for _, v := range s {
		if v != x {
			out = append(out, v)
		}
	}
	return out
}

// jsonRepr 把 to_jsonb 的结果转换为第 5.5.4 节的 JSON 表示：decimal / money 为十进制字符串
// （由 type: number 推断的 decimal 保持数字）。
func jsonRepr(f *model.Field, v any) any {
	if f.Type.DecimalString() && !f.JSONNumber {
		if n, ok := v.(json.Number); ok {
			return n.String()
		}
	}
	return v
}
