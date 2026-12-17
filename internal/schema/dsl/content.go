package dsl

import (
	"bytes"
	"fmt"
	"sort"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// Content 返回 dsl_version.content 的规范化 JSON（第 5.3.3 节）：{"resources": [...]}，
// 按 (kind, metadata.name) 排序；资源内保持 DSL 中的键顺序。
//
// 注意：PostgreSQL jsonb 不保存键顺序，字段顺序（列顺序、默认表单顺序）只能从 sources 恢复。
func Content(docs []*Document) []byte {
	sorted := append([]*Document(nil), docs...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Kind() != sorted[j].Kind() {
			return sorted[i].Kind() < sorted[j].Kind()
		}
		return sorted[i].Name() < sorted[j].Name()
	})
	var buf bytes.Buffer
	buf.WriteString(`{"resources":[`)
	for i, d := range sorted {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.Write(d.JSON)
	}
	buf.WriteString(`]}`)
	return buf.Bytes()
}

// Sources 返回 dsl_version.sources：资源稳定 ID → 原始 YAML 文本（第 5.3.3 节）。
// 以 JSON 提交的资源转换为 YAML 文本（保持键顺序）。资源缺少 id 时报错（应先执行 AssignIDs）。
func Sources(docs []*Document) (map[string]string, error) {
	out := map[string]string{}
	for _, d := range docs {
		id := d.ID()
		if id == "" {
			return nil, fmt.Errorf("%s/%s 缺少 metadata.id", d.Kind(), d.Name())
		}
		if _, dup := out[id]; dup {
			return nil, fmt.Errorf("稳定 ID %s 重复", id)
		}
		src := d.Source
		if isJSONDoc(d) {
			y, err := yaml.JSONToYAML(d.JSON)
			if err != nil {
				return nil, fmt.Errorf("%s/%s 转换为 YAML: %w", d.Kind(), d.Name(), err)
			}
			src = string(y)
		}
		out[id] = src
	}
	return out, nil
}

// isJSONDoc 报告文档是否以 JSON（流格式映射）书写。
func isJSONDoc(d *Document) bool {
	if d.ast == nil {
		return false
	}
	m, ok := unwrap(d.ast.Body).(*ast.MappingNode)
	return ok && m.IsFlowStyle && strings.HasPrefix(strings.TrimSpace(d.Source), "{")
}

// NormalizeCalls 把 Workflow 中的简写 call: zeokeel 规范化为完整形式 call: zeokeel:1.0.0@default（第 5.7 节），
// 基于原始文本修改，保留注释与键顺序。
func NormalizeCalls(src []byte) ([]byte, Diagnostics) {
	docs, ds := Parse(src)
	if ds.HasErrors() {
		return nil, ds
	}
	text := string(src)
	var edits []edit
	for _, d := range docs {
		if d.Kind() != KindWorkflow {
			continue
		}
		walkMappings(d.nodeAt("/spec/do"), "", func(_ string, mv *ast.MappingValueNode) {
			if mv.Key.GetToken().Value != "call" {
				return
			}
			tk := unwrap(mv.Value).GetToken()
			if tk == nil || tk.Value != brand.ID {
				return
			}
			if e, ok := prefixEdit(text, d, tk, brand.ID, ZeoKeelCall); ok {
				edits = append(edits, e)
			}
		})
	}
	return []byte(applyEdits(text, edits)), nil
}

// ZeoKeelCall 是调用平台能力的默认目录函数（第 5.7 节）。
var ZeoKeelCall = brand.CallDefault
