package dsl

import (
	"fmt"
	"slices"
	"strings"
)

// StorageVersion 是存储版本（第 5.2.2、5.2.3 节）：数据库中只保存存储版本。
const StorageVersion = VersionV1

// ConvertVersion 把每个资源的 apiVersion 转换为版本 to（中心辐射式转换，第 5.2.2 节）。
// 目前支持的两个版本结构相同，转换只改 apiVersion 的版本部分；组名、注释与键顺序保持不变（基于原始文本修改）。
// changed 报告是否有资源被改写。
func ConvertVersion(src []byte, to string) (out []byte, changed bool, ds Diagnostics) {
	if !slices.Contains(SupportedVersions, to) {
		return nil, false, Diagnostics{{Severity: SeverityError, Step: 1, Code: CodeAPIVersion, Doc: -1,
			Message: fmt.Sprintf("不支持的目标 DSL 版本 %q（支持：%s）", to, strings.Join(SupportedVersions, "、"))}}
	}
	docs, ds := Parse(src)
	if ds.HasErrors() {
		return nil, false, ds
	}
	text := string(src)
	var edits []edit
	for _, d := range docs {
		group, ver, ok := ParseAPIVersion(d.APIVersion())
		if !ok || !slices.Contains(SupportedVersions, ver) {
			p := d.Pos("/apiVersion")
			ds = append(ds, Diagnostic{Severity: SeverityError, Step: 1, Code: CodeAPIVersion, Doc: d.Index,
				Kind: d.Kind(), Name: d.Name(), Path: "/apiVersion", Line: p.Line, Column: p.Column,
				Message: fmt.Sprintf("apiVersion %q 不是受支持的 DSL 版本", d.APIVersion())})
			continue
		}
		if ver == to {
			continue
		}
		n := d.nodeAt("/apiVersion")
		if n == nil {
			continue
		}
		if e, ok := prefixEdit(text, d, n.GetToken(), APIVersion(group, ver), APIVersion(group, to)); ok {
			edits = append(edits, e)
		}
	}
	if ds.HasErrors() {
		return nil, false, ds
	}
	return []byte(applyEdits(text, edits)), len(edits) > 0, nil
}
