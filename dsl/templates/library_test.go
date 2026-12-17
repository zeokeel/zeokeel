package templates

import (
	"io/fs"
	"path"
	"slices"
	"testing"
	"time"
	"unicode/utf8"
)

// categoryOf 是第 14.8.1 节分类表：每个模板的分类。
var categoryOf = map[string]string{
	"crm": "sales", "oa": "admin", "visitor": "admin", "asset": "admin", "expense": "finance", "contract": "finance",
	"purchase": "procurement", "inventory": "procurement", "recruit": "hr", "itsm": "it", "project": "project",
	"inspection": "quality",
}

func TestCategoriesTable(t *testing.T) {
	var codes []string
	for _, c := range Categories() {
		codes = append(codes, c.Code)
		if c.Title == "" {
			t.Errorf("分类 %s 缺少显示名", c.Code)
		}
	}
	want := []string{"sales", "admin", "finance", "procurement", "hr", "it", "project", "quality"}
	if !slices.Equal(codes, want) {
		t.Fatalf("Categories() = %v，期望 %v", codes, want)
	}
	for _, n := range Names() {
		if _, ok := categoryOf[n]; !ok {
			t.Errorf("模板 %s 不在第 14.8.1 节分类表中", n)
		}
	}
}

// TestLibraryMeta：每个内嵌模板的 template.yaml 合法（ReadMeta 的校验）、标题与 Application 一致、分类与第 14.8.1 节
// 分类表一致，带示例数据（第 19 章 ADR-025：每个模板都必须带 samples/）。
func TestLibraryMeta(t *testing.T) {
	for _, n := range Names() {
		t.Run(n, func(t *testing.T) {
			m, err := MetaOf(n)
			if err != nil {
				t.Fatal(err)
			}
			app := mustApp(t, n)
			if m.Title != app.Application.Metadata.Title {
				t.Errorf("title %q 应等于 Application.metadata.title %q", m.Title, app.Application.Metadata.Title)
			}
			if m.Category != categoryOf[n] {
				t.Errorf("category = %q，第 14.8.1 节为 %q", m.Category, categoryOf[n])
			}
			if utf8.RuneCountInString(m.Description) < 40 || len(m.Industries) == 0 || len(m.Tags) == 0 || len(m.Screenshots) == 0 {
				t.Errorf("说明、行业、标签、截图位应完整：%+v", m)
			}
			if !m.Samples || !HasSamples(FS(), n) {
				t.Errorf("应带示例数据（samples: true 且 samples/ 非空）")
			}
			if _, err := fs.Stat(FS(), path.Join(n, "samples")); err != nil {
				t.Errorf("缺少 samples/ 目录")
			}
		})
	}
}

// TestList：按分类顺序、同类按名字排序，覆盖全部模板。
func TestList(t *testing.T) {
	list, err := List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != len(Names()) {
		t.Fatalf("List() 有 %d 项，模板 %d 个", len(list), len(Names()))
	}
	idx := map[string]int{}
	for i, c := range Categories() {
		idx[c.Code] = i
	}
	for i := 1; i < len(list); i++ {
		a, b := list[i-1], list[i]
		if idx[a.Category] > idx[b.Category] || idx[a.Category] == idx[b.Category] && a.Name > b.Name {
			t.Errorf("顺序错误：%s 在 %s 之前", a.Name, b.Name)
		}
	}
}

func TestResolveSampleValue(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	now := time.Date(2026, 12, 10, 18, 30, 15, 0, time.UTC) // 上海 12 月 11 日 02:30
	for in, want := range map[string]any{
		"$today": "2026-12-11", "$today+3": "2026-12-14", "$today-11": "2026-11-30",
		"$now": "2026-12-11T02:30:00+08:00", "$now-2h": "2026-12-11T00:30:00+08:00", "$now+1d": "2026-12-12T02:30:00+08:00",
		"$now+15m": "2026-12-11T02:45:00+08:00", "$now+2": "2026-12-13T02:30:00+08:00", "普通文本": "普通文本",
		"$year": 2026, "$year+1": 2027, "$year-2": 2024, // 年度（整数），用于预算等按年的示例
	} {
		got, err := ResolveSampleValue(in, now, loc)
		if err != nil || got != want {
			t.Errorf("ResolveSampleValue(%q) = %v, %v，期望 %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"$today+2h", "$yesterday", "$now+x", "$year+1d"} {
		if _, err := ResolveSampleValue(bad, now, loc); err == nil {
			t.Errorf("ResolveSampleValue(%q) 应失败", bad)
		}
	}
	if v, _ := ResolveSampleValue(42, now, loc); v != 42 {
		t.Errorf("非字符串应原样返回")
	}
	got, _ := ResolveSampleValue([]any{"$today", "a"}, now, loc)
	if !slices.Equal(got.([]any), []any{"2026-12-11", "a"}) {
		t.Errorf("数组换算 = %v", got)
	}
	if id, ok := SampleRef("@c1"); !ok || id != "c1" {
		t.Errorf("SampleRef(@c1) = %q, %v", id, ok)
	}
	for _, v := range []any{"c1", "@", 3} {
		if _, ok := SampleRef(v); ok {
			t.Errorf("SampleRef(%v) 不是引用", v)
		}
	}
}
