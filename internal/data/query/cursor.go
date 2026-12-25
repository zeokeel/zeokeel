package query

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/zeokeel/zeokeel/internal/crypto"
)

// cursor 是游标内容（第 7.2.2 节）：最后一行各排序列的值（含 NULL）+ id，以及排序定义的摘要。
type cursor struct {
	Sort   string            `json:"s"`
	Values []json.RawMessage `json:"v"`
	ID     string            `json:"id"`
}

// sortDigest 返回排序定义的摘要。
func sortDigest(keys []sortKey) string {
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		d := "asc"
		if k.desc {
			d = "desc"
		}
		parts = append(parts, k.field.ID+":"+d)
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, ",")))
	return hex.EncodeToString(sum[:8])
}

// encodeCursor 编码并签名游标：Base64(JSON) "." Base64(HMAC)。
func encodeCursor(s Signer, c *cursor) (string, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	mac := s.Sign(crypto.PurposeCursor, b)
	enc := base64.RawURLEncoding
	return enc.EncodeToString(b) + "." + enc.EncodeToString(mac), nil
}

// decodeCursor 校验签名并解析游标；排序定义与请求不一致时返回 invalid_input。
func decodeCursor(s Signer, tok, digest string, nkeys int) (*cursor, error) {
	bad := invalid("cursor 无效")
	enc := base64.RawURLEncoding
	body, sig, ok := strings.Cut(tok, ".")
	if !ok {
		return nil, bad
	}
	b, err1 := enc.DecodeString(body)
	mac, err2 := enc.DecodeString(sig)
	if err1 != nil || err2 != nil || s == nil || !s.Verify(crypto.PurposeCursor, b, mac) {
		return nil, bad
	}
	var c cursor
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err := d.Decode(&c); err != nil {
		return nil, bad
	}
	if c.Sort != digest {
		return nil, invalid("cursor 的排序定义与本次请求不一致")
	}
	if len(c.Values) != nkeys || c.ID == "" {
		return nil, bad
	}
	return &c, nil
}

// cursorText 把游标中的 JSON 值转换为参数文本；null 返回 ok = false。
func cursorText(raw json.RawMessage) (string, bool) {
	v, err := decodeValue(raw)
	if err != nil || v == nil {
		return "", false
	}
	switch t := v.(type) {
	case string:
		return t, true
	case json.Number:
		return t.String(), true
	case bool:
		if t {
			return "true", true
		}
		return "false", true
	}
	return string(raw), true
}

// keyset 生成 "排在游标行之后" 的谓词（第 7.3.1 节）：每个排序位置一个分支，最后一个分支比较 id。
// 游标值是否为 NULL 在编译时已知，不生成运行时分支。
// 全部排序列 NOT NULL 且方向一致时改用行值比较，可直接作为排序索引的扫描条件（ADR-535）。
func (c *compiler) keyset(keys []sortKey, cur *cursor) string {
	if sql, ok := c.rowKeyset(keys, cur); ok {
		return sql
	}
	params := make([]string, len(keys))
	param := func(i int, v string) string {
		if params[i] == "" {
			params[i] = c.b.param(v) + "::" + keys[i].field.Type.CastType()
		}
		return params[i]
	}
	eq := func(j int) string {
		cl := col("t", keys[j].field.Name)
		v, ok := cursorText(cur.Values[j])
		if !ok {
			return cl + " IS NULL"
		}
		return cl + " = " + param(j, v)
	}
	var branches []string
	for i, k := range keys {
		v, ok := cursorText(cur.Values[i])
		if !ok {
			continue // vi 为 NULL：NULLS LAST 之后没有更大的值，分支恒假
		}
		parts := make([]string, 0, i+1)
		for j := 0; j < i; j++ {
			parts = append(parts, eq(j))
		}
		cl := col("t", k.field.Name)
		op := " > "
		if k.desc {
			op = " < "
		}
		after := cl + op + param(i, v)
		if !k.field.NotNull {
			after = "(" + after + " OR " + cl + " IS NULL)"
		}
		branches = append(branches, joinAnd(append(parts, after)))
	}
	parts := make([]string, 0, len(keys)+1)
	for j := range keys {
		parts = append(parts, eq(j))
	}
	op := " > "
	if len(keys) > 0 && keys[len(keys)-1].desc {
		op = " < "
	}
	parts = append(parts, `t."id"`+op+c.b.param(cur.ID)+"::"+idCast(c.obj))
	branches = append(branches, joinAnd(parts))
	if len(branches) == 1 {
		return branches[0]
	}
	return "(" + strings.Join(branches, " OR ") + ")"
}

// rowKeyset 生成 (c1, …, id) > ($1, …, $id)；方向不一致、含可空列或游标值为 NULL 时返回 false。
func (c *compiler) rowKeyset(keys []sortKey, cur *cursor) (string, bool) {
	if len(keys) == 0 {
		return "", false
	}
	for _, k := range keys {
		if !k.field.NotNull || k.desc != keys[0].desc {
			return "", false
		}
	}
	vals := make([]string, len(keys))
	for i := range keys {
		v, ok := cursorText(cur.Values[i])
		if !ok {
			return "", false
		}
		vals[i] = v
	}
	cols := make([]string, 0, len(keys)+1)
	params := make([]string, 0, len(keys)+1)
	for i, k := range keys {
		cols = append(cols, col("t", k.field.Name))
		params = append(params, c.b.param(vals[i])+"::"+k.field.Type.CastType())
	}
	cols = append(cols, `t."id"`)
	params = append(params, c.b.param(cur.ID)+"::"+idCast(c.obj))
	op := " > "
	if keys[0].desc {
		op = " < "
	}
	return "(" + strings.Join(cols, ", ") + ")" + op + "(" + strings.Join(params, ", ") + ")", true
}

func joinAnd(parts []string) string {
	if len(parts) == 1 {
		return parts[0]
	}
	return "(" + strings.Join(parts, " AND ") + ")"
}
