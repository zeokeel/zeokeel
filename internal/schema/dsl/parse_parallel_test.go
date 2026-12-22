package dsl

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// TestParseParallelMatchesSequential：文档多到并行解析时，序号、诊断（含语法错误的行号）与顺序解析一致（ADR-504）。
func TestParseParallelMatchesSequential(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 3*parallelParseMin; i++ {
		switch {
		case i == 70:
			b.WriteString("---\n# 只有注释\n")
		case i == 100:
			b.WriteString("---\nkind: Object\nmetadata: {name: [bad\n")
		default:
			fmt.Fprintf(&b, "---\napiVersion: zeokeel.com/v1\nkind: Role\nmetadata: {name: r%d}\nspec: {}\n", i)
		}
	}
	src := b.String()
	docs, ds := Parse([]byte(src))

	var chunks []chunk
	for _, ch := range splitDocuments(src) {
		if strings.TrimSpace(ch.text) != "" {
			chunks = append(chunks, ch)
		}
	}
	var wantIdx []int
	var wantDiag Diagnostics
	idx := 0
	for _, ch := range chunks {
		pc := parseChunk(ch, false)
		switch {
		case pc.diag != nil:
			d := *pc.diag
			d.Doc = idx
			wantDiag = append(wantDiag, d)
		case pc.doc != nil:
			wantIdx = append(wantIdx, idx)
		default:
			continue
		}
		idx++
	}
	var gotIdx []int
	for _, d := range docs {
		gotIdx = append(gotIdx, d.Index)
	}
	if !reflect.DeepEqual(gotIdx, wantIdx) {
		t.Fatalf("文档序号与顺序解析不一致")
	}
	if !reflect.DeepEqual(ds, wantDiag) || len(ds) != 1 || ds[0].Line == 0 {
		t.Fatalf("诊断 = %+v，期望 %+v", ds, wantDiag)
	}
	if docs[69].Name() != "r69" || docs[70].Name() != "r71" {
		t.Fatalf("只有注释的文档不应占序号：%s %s", docs[69].Name(), docs[70].Name())
	}
}
