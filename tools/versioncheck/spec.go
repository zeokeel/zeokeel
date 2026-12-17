package main

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/zeokeel/zeokeel/tools/internal/specmd"
)

// Entry 是第 2 章版本表中的一个依赖。
type Entry struct {
	Name     string // Go 模块（或包）路径；npm 包名
	Version  string
	Optional bool // 用途中标注了后续里程碑（P1/P2）：未引入时不报错，引入后必须一致
}

// Spec 是从第 2 章解析出的版本表。
type Spec struct {
	Runtime map[string]string // 2.1 节：组件名 → 版本（容器基础镜像为镜像引用）
	Go      []Entry           // 2.2.x 节
	Web     []Entry           // 2.3 节
	Tools   map[string]string // 2.2.x 节中非 Go 模块的外部工具（如 k6）：名称 → 版本，在 CI 配置中用 <名称>-version 固定
}

var (
	reVersion = regexp.MustCompile(`v?\d+\.\d+\.\d+(?:-[0-9A-Za-z.]+(?:-[0-9A-Za-z.]+)*)?(?:\+incompatible)?`)
	reShort   = regexp.MustCompile(`\d+\.\d+(?:\.\d+)?`)
	reLater   = regexp.MustCompile(`P[1-9]`)
)

// head 截取单元格中说明文字之前的部分（全角/半角括号、逗号之后是说明）。
func head(cell string) string {
	cut := len(cell)
	for _, sep := range []string{"（", "(", "，"} {
		if i := strings.Index(cell, sep); i >= 0 && i < cut {
			cut = i
		}
	}
	return cell[:cut]
}

// pair 把名称与版本对应起来：数量相同时逐个对应，只有一个版本时适用于全部名称。
func pair(names, versions []string, optional bool) ([]Entry, error) {
	if len(names) == 0 || len(versions) == 0 {
		return nil, nil
	}
	var out []Entry
	for i, n := range names {
		var v string
		switch {
		case len(versions) == len(names):
			v = versions[i]
		case len(versions) == 1:
			v = versions[0]
		default:
			return nil, fmt.Errorf("%v 有 %d 个版本，无法对应", names, len(versions))
		}
		out = append(out, Entry{Name: n, Version: v, Optional: optional})
	}
	return out, nil
}

// goModules 解析 Go 模块列：`a` + `b` 中不含域名的 `b` 是相对 `a` 的子模块。
func goModules(cell string) []string {
	var out []string
	for _, t := range specmd.Ticks(head(cell)) {
		first := t
		if i := strings.IndexByte(t, '/'); i >= 0 {
			first = t[:i]
		}
		switch {
		case strings.Contains(t, " "):
			continue // 不是模块路径（如 `go vet`）
		case !strings.Contains(first, "."):
			if len(out) == 0 {
				continue // 不是模块路径（如 `staticcheck`）
			}
			t = out[0] + "/" + t
		}
		out = append(out, t)
	}
	return out
}

// ParseSpec 解析第 2 章（docs/spec/02-tech-baseline.md）的版本表。
func ParseSpec(md string) (Spec, error) {
	s := Spec{Runtime: map[string]string{}, Tools: map[string]string{}}
	var section string
	rowInTable := 0
	var errs []error
	for _, line := range strings.Split(md, "\n") {
		if m := specmd.HeadingRE.FindStringSubmatch(line); m != nil {
			section = m[1]
			rowInTable = 0
			continue
		}
		if !strings.HasPrefix(strings.TrimSpace(line), "|") {
			rowInTable = 0
			continue
		}
		rowInTable++
		if rowInTable <= 2 { // 表头与分隔行
			continue
		}
		c := specmd.Cells(line)
		switch {
		case section == "2.1" && len(c) >= 2:
			if t := specmd.Ticks(c[1]); len(t) > 0 && strings.Contains(t[0], ":") {
				s.Runtime[c[0]] = t[0]
			} else if v := reShort.FindString(head(c[1])); v != "" {
				s.Runtime[c[0]] = v
			}
		case strings.HasPrefix(section, "2.2.") && len(c) >= 3:
			vs := reVersion.FindAllString(head(c[2]), -1)
			if t := specmd.Ticks(head(c[1])); len(t) == 1 && len(vs) == 1 && len(goModules(c[1])) == 0 && !strings.Contains(t[0], " ") {
				s.Tools[t[0]] = vs[0]
				continue
			}
			es, err := pair(goModules(c[1]), vs, reLater.MatchString(c[0]))
			if err != nil {
				errs = append(errs, fmt.Errorf("第 %s 节：%w", section, err))
			}
			s.Go = append(s.Go, es...)
		case section == "2.3" && len(c) >= 3:
			es, err := pair(specmd.Ticks(head(c[1])), reVersion.FindAllString(head(c[2]), -1), reLater.MatchString(c[0]))
			if err != nil {
				errs = append(errs, fmt.Errorf("第 %s 节：%w", section, err))
			}
			s.Web = append(s.Web, es...)
		}
	}
	if len(s.Runtime) == 0 {
		errs = append(errs, errors.New("未找到第 2.1 节运行环境表"))
	}
	if len(s.Go) == 0 {
		errs = append(errs, errors.New("未找到第 2.2 节 Go 依赖表"))
	}
	if len(s.Web) == 0 {
		errs = append(errs, errors.New("未找到第 2.3 节前端依赖表"))
	}
	return s, errors.Join(errs...)
}
