package query

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/expr/sqlgen"
)

// Builder 供写入管道拼接参数化 SQL：参数编号、片段重编号、行级与共享谓词。
type Builder struct {
	c *compiler
}

// NewBuilder 创建 Builder。
func NewBuilder(app *model.App, user *model.Subject) *Builder {
	return &Builder{c: &compiler{env: &Env{App: app, User: user}, b: &builder{}}}
}

// Param 追加参数并返回占位符。
func (b *Builder) Param(v any) string { return b.c.b.param(v) }

// Frag 并入一个参数从 $1 起编号的片段；空片段为 true。
func (b *Builder) Frag(f sqlgen.Fragment) string { return b.c.b.frag(f) }

// Args 返回累积的参数。
func (b *Builder) Args() []any { return b.c.b.args }

// Rows 返回读行集合谓词（条目行谓词之 OR，再 OR 共享）；没有条目时为 false（第 8.8 节读规则第 1 条）。
func (b *Builder) Rows(o *model.Object, alias string, entries []model.Entry) string {
	return b.c.rows(&access{obj: o, entries: entries}, alias)
}

// EditShare 返回 edit 级共享谓词（第 8.9 节；update 的第二种授权途径，第 8.8 节写规则第 1 条）。
func (b *Builder) EditShare(o *model.Object, alias string) string {
	return b.c.shareLevel(o, alias, true)
}

// Share 返回共享谓词（第 8.9 节；read 与 edit 级）。
func (b *Builder) Share(o *model.Object, alias string) string { return b.c.share(o, alias) }

// Ident 引用标识符。
func Ident(parts ...string) string { return ident(parts...) }

// ArrayCast 返回数组参数（[]string）转换为类型 t 的列的写法。
func ArrayCast(t model.LogicalType) string { return arrayCast(t) }

// RecordJSON 把 to_jsonb(行) 转换为记录的 JSON 表示（第 5.5.4 节）：decimal / money 为十进制字符串，
// integer 为 int64，值为 NULL 的字段与内部列（_calc_rev 等）省略。
func RecordJSON(o *model.Object, b []byte) (map[string]any, error) {
	v, err := decodeValue(b)
	if err != nil {
		return nil, err
	}
	raw, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("记录不是对象: %s", b)
	}
	out := make(map[string]any, len(raw))
	for k, x := range raw {
		if x == nil || strings.HasPrefix(k, "_") {
			continue
		}
		f := o.Field(k)
		if f == nil || f.Name != k {
			continue
		}
		if f.Encrypted {
			if x = openField(f, x); x == nil {
				continue
			}
		}
		x = jsonRepr(f, x)
		if n, ok := x.(json.Number); ok && f.Type == model.TypeInteger {
			if i, err := n.Int64(); err == nil {
				x = i
			}
		}
		out[k] = x
	}
	return out, nil
}
