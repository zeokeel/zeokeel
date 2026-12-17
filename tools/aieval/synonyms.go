package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"

	"github.com/goccy/go-yaml"

	"github.com/zeokeel/zeokeel/internal/assistant"
)

// synonymsFile 是用例目录下的对象同义名表（子目录，不被当作用例读取）。
const synonymsFile = "synonyms/objects.yaml"

// Synonyms 是对象同义名表：用例名 → 断言中的期望对象名 → 业务上等价的候选名（按优先顺序）。
// 候选 DSL 中没有期望对象、但有某个候选名的对象时，引用该期望对象的断言（resource、approval、field 等）
// 一律改用实际名字判断；其他断言不放宽。
type Synonyms map[string]map[string][]string

// LoadSynonyms 读取同义名表；文件不存在时返回空表。
func LoadSynonyms(path string) (Synonyms, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Synonyms{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取同义名表: %w", err)
	}
	s := Synonyms{}
	if err := yaml.UnmarshalWithOptions(b, &s, yaml.Strict()); err != nil {
		return nil, fmt.Errorf("同义名表 %s: %w", path, err)
	}
	return s, nil
}

// bindSynonyms 按候选 DSL 把每个期望对象绑定到实际名字：期望名存在即用期望名（精确）；否则取第一个存在、
// 且未被其他期望对象占用的候选名（同义）。返回改写后的断言副本与同义绑定（期望名 → 实际名，精确匹配不列出）。
// absent 断言不改写。
func bindSynonyms(r assistant.Resources, as []assistant.Assertion, syn map[string][]string) ([]assistant.Assertion, map[string]string) {
	out := slices.Clone(as)
	if len(syn) == 0 {
		return out, nil
	}
	// 已被占用的实际对象名：断言中期望的、且存在的对象
	used := map[string]bool{}
	var expected []string
	for _, a := range as {
		for _, n := range []string{objectOf(a), a.Object} {
			if n != "" && !slices.Contains(expected, n) {
				expected = append(expected, n)
				if r.Get("Object", n) != nil {
					used[n] = true
				}
			}
		}
	}
	bound := map[string]string{}
	for _, canon := range expected {
		if used[canon] {
			continue
		}
		for _, alt := range syn[canon] {
			if !used[alt] && r.Get("Object", alt) != nil {
				bound[canon], used[alt] = alt, true
				break
			}
		}
	}
	if len(bound) == 0 {
		return out, nil
	}
	for i := range out {
		if alt, ok := bound[objectOf(out[i])]; ok {
			out[i].Name = alt
		}
		if alt, ok := bound[out[i].Object]; ok {
			out[i].Object = alt
		}
	}
	return out, bound
}

// objectOf 返回断言 "对象存在" 所期望的对象名（resource 且 kind = Object、非 absent）。
func objectOf(a assistant.Assertion) string {
	if a.Type == "resource" && a.Kind == "Object" && !a.Absent {
		return a.Name
	}
	return ""
}
