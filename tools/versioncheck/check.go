package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"

	"github.com/goccy/go-yaml"
)

// Require 是 go.mod 中的一条 require。
type Require struct {
	Path, Version string
	Indirect      bool
}

// GoMod 是 go.mod 中用到的部分。
type GoMod struct {
	Go, Toolchain string
	Require       []Require
}

// ParseGoMod 解析 go.mod 的 go、toolchain 与 require 指令。
func ParseGoMod(text string) (GoMod, error) {
	var m GoMod
	inBlock := false
	for n, raw := range strings.Split(text, "\n") {
		line, comment, _ := strings.Cut(raw, "//")
		f := strings.Fields(line)
		if inBlock {
			if len(f) == 1 && f[0] == ")" {
				inBlock = false
				continue
			}
			if len(f) == 0 {
				continue
			}
			if len(f) != 2 {
				return m, fmt.Errorf("go.mod 第 %d 行无法解析：%q", n+1, raw)
			}
			m.Require = append(m.Require, Require{Path: f[0], Version: f[1], Indirect: strings.Contains(comment, "indirect")})
			continue
		}
		if len(f) == 0 {
			continue
		}
		switch f[0] {
		case "go":
			if len(f) == 2 {
				m.Go = f[1]
			}
		case "toolchain":
			if len(f) == 2 {
				m.Toolchain = f[1]
			}
		case "require":
			switch {
			case len(f) == 2 && f[1] == "(":
				inBlock = true
			case len(f) == 3:
				m.Require = append(m.Require, Require{Path: f[1], Version: f[2], Indirect: strings.Contains(comment, "indirect")})
			default:
				return m, fmt.Errorf("go.mod 第 %d 行无法解析：%q", n+1, raw)
			}
		}
	}
	if inBlock {
		return m, errors.New("go.mod 的 require 块未闭合")
	}
	return m, nil
}

// LockDep 是 pnpm 锁文件 importers 中的一个依赖。
type LockDep struct {
	Specifier string `yaml:"specifier"`
	Version   string `yaml:"version"`
	Dev       bool   `yaml:"-"`
}

// Lock 是 pnpm 锁文件中用到的部分。
type Lock struct {
	Pnpm      string                        // packageManagerDependencies 中 pnpm 的版本
	Importers map[string]map[string]LockDep // 工作区路径 → 包名 → 依赖
}

type lockImporter struct {
	Dependencies               map[string]LockDep `yaml:"dependencies"`
	DevDependencies            map[string]LockDep `yaml:"devDependencies"`
	OptionalDependencies       map[string]LockDep `yaml:"optionalDependencies"`
	PackageManagerDependencies map[string]LockDep `yaml:"packageManagerDependencies"`
}

type lockDoc struct {
	Importers map[string]lockImporter `yaml:"importers"`
}

// ParseLock 解析 pnpm 锁文件（pnpm 11+ 为多文档 YAML：第一个文档记录 pnpm 自身）。
func ParseLock(data []byte) (Lock, error) {
	l := Lock{Importers: map[string]map[string]LockDep{}}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var d lockDoc
		if err := dec.Decode(&d); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return l, fmt.Errorf("解析 pnpm 锁文件：%w", err)
		}
		for path, imp := range d.Importers {
			if p, ok := imp.PackageManagerDependencies["pnpm"]; ok {
				l.Pnpm = p.Version
			}
			deps := l.Importers[path]
			if deps == nil {
				deps = map[string]LockDep{}
			}
			for n, dep := range imp.Dependencies {
				deps[n] = dep
			}
			for n, dep := range imp.OptionalDependencies {
				deps[n] = dep
			}
			for n, dep := range imp.DevDependencies {
				dep.Dev = true
				deps[n] = dep
			}
			if len(deps) > 0 {
				l.Importers[path] = deps
			}
		}
	}
	return l, nil
}

// Inputs 是一致性检查的全部输入。
type Inputs struct {
	Spec        Spec
	GoMod       GoMod
	Lock        Lock
	PackageJSON []byte            // web/package.json
	Dockerfile  string            // deploy/Dockerfile
	CI          map[string]string // .github/workflows 下的文件名 → 内容
}

func sorted(v []string) []string {
	sort.Strings(v)
	return v
}

func sortedKeys[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func majorMinor(v string) string {
	p := strings.SplitN(v, ".", 3)
	if len(p) < 2 {
		return v
	}
	return p[0] + "." + p[1]
}

// CheckGo 对比第 2 章的 Go 依赖表与 go.mod；go.mod 之外的工具在 CI 配置中固定版本（go run 模块@版本）。
func CheckGo(in Inputs) []string {
	var out []string
	if want := in.Spec.Runtime["Go"]; want != "" {
		if in.GoMod.Toolchain != "go"+want {
			out = append(out, fmt.Sprintf("go.mod toolchain 为 %q，第 2 章要求 go%s", in.GoMod.Toolchain, want))
		}
		if in.GoMod.Go != majorMinor(want) {
			out = append(out, fmt.Sprintf("go.mod go 指令为 %q，第 2 章要求 %s", in.GoMod.Go, majorMinor(want)))
		}
	}
	for _, e := range in.Spec.Go {
		var best *Require
		for i, r := range in.GoMod.Require {
			if (e.Name == r.Path || strings.HasPrefix(e.Name, r.Path+"/")) && (best == nil || len(r.Path) > len(best.Path)) {
				best = &in.GoMod.Require[i]
			}
		}
		if best != nil {
			if best.Version != e.Version {
				out = append(out, fmt.Sprintf("go.mod 中 %s 为 %s，第 2 章（%s）为 %s", best.Path, best.Version, e.Name, e.Version))
			}
			continue
		}
		re := regexp.MustCompile(regexp.QuoteMeta(e.Name) + `(?:/[^@\s"']*)?@(v[^\s"']+)`)
		found := false
		for _, name := range sortedKeys(in.CI) {
			for _, m := range re.FindAllStringSubmatch(in.CI[name], -1) {
				found = true
				if m[1] != e.Version {
					out = append(out, fmt.Sprintf("%s 中 %s@%s，第 2 章为 %s", name, e.Name, m[1], e.Version))
				}
			}
		}
		if !found && !e.Optional {
			out = append(out, fmt.Sprintf("第 2 章的 %s %s 不在 go.mod 中，也未在 CI 配置中固定版本", e.Name, e.Version))
		}
	}
	for _, r := range in.GoMod.Require {
		if r.Indirect {
			continue
		}
		covered := false
		for _, e := range in.Spec.Go {
			if e.Name == r.Path || strings.HasPrefix(r.Path, e.Name+"/") || strings.HasPrefix(e.Name, r.Path+"/") {
				covered = true
				break
			}
		}
		if !covered {
			out = append(out, fmt.Sprintf("go.mod 直接依赖 %s %s 未登记在第 2 章", r.Path, r.Version))
		}
	}
	return sorted(out)
}

type packageJSON struct {
	PackageManager string            `json:"packageManager"`
	Engines        map[string]string `json:"engines"`
}

// CheckWeb 对比第 2 章的前端依赖表、pnpm 与 Node 版本和 web/pnpm-lock.yaml、web/package.json。
func CheckWeb(in Inputs) []string {
	var out []string
	pnpm, node := in.Spec.Runtime["pnpm"], in.Spec.Runtime["Node.js"]
	if pnpm != "" && in.Lock.Pnpm != pnpm {
		out = append(out, fmt.Sprintf("pnpm-lock.yaml 中 pnpm 为 %q，第 2 章为 %s", in.Lock.Pnpm, pnpm))
	}
	var pj packageJSON
	if err := json.Unmarshal(in.PackageJSON, &pj); err != nil {
		out = append(out, fmt.Sprintf("web/package.json 无法解析：%v", err))
	} else {
		if pnpm != "" {
			pm, _, _ := strings.Cut(pj.PackageManager, "+")
			if pm != "pnpm@"+pnpm {
				out = append(out, fmt.Sprintf("web/package.json packageManager 为 %q，第 2 章为 pnpm@%s", pj.PackageManager, pnpm))
			}
			if v, ok := pj.Engines["pnpm"]; ok && v != ">="+pnpm {
				out = append(out, fmt.Sprintf("web/package.json engines.pnpm 为 %q，第 2 章为 >=%s", v, pnpm))
			}
		}
		if node != "" && pj.Engines["node"] != ">="+node {
			out = append(out, fmt.Sprintf("web/package.json engines.node 为 %q，第 2 章为 >=%s", pj.Engines["node"], node))
		}
	}
	want := map[string]string{}
	for _, e := range in.Spec.Web {
		want[e.Name] = e.Version
	}
	for _, imp := range sortedKeys(in.Lock.Importers) {
		deps := in.Lock.Importers[imp]
		for _, name := range sortedKeys(deps) {
			d := deps[name]
			if strings.HasPrefix(d.Specifier, "workspace:") || strings.HasPrefix(d.Version, "link:") {
				continue
			}
			v, ok := want[name]
			if !ok {
				out = append(out, fmt.Sprintf("%s 的依赖 %s %s 未登记在第 2 章", imp, name, d.Specifier))
				continue
			}
			if d.Specifier != v {
				out = append(out, fmt.Sprintf("%s 的 %s 声明为 %q，第 2 章为 %s（必须写精确版本）", imp, name, d.Specifier, v))
			}
			if got, _, _ := strings.Cut(d.Version, "("); got != v {
				out = append(out, fmt.Sprintf("%s 的 %s 锁定为 %s，第 2 章为 %s", imp, name, got, v))
			}
		}
	}
	return sorted(out)
}

var reFrom = regexp.MustCompile(`(?mi)^\s*FROM\s+(?:--platform=\S+\s+)?(\S+)`)

// CheckDocker 检查 Dockerfile 的构建与基础镜像版本（Node、Go、distroless）。
func CheckDocker(in Inputs) []string {
	var images []string
	for _, m := range reFrom.FindAllStringSubmatch(in.Dockerfile, -1) {
		images = append(images, strings.TrimPrefix(m[1], "docker.io/library/"))
	}
	has := func(prefix string) bool {
		for _, img := range images {
			if img == prefix || strings.HasPrefix(img, prefix+"-") || strings.HasPrefix(img, prefix+"@") {
				return true
			}
		}
		return false
	}
	var out []string
	if v := in.Spec.Runtime["Node.js"]; v != "" && !has("node:"+v) {
		out = append(out, fmt.Sprintf("Dockerfile 未使用 node:%s 构建前端", v))
	}
	if v := in.Spec.Runtime["Go"]; v != "" && !has("golang:"+v) {
		out = append(out, fmt.Sprintf("Dockerfile 未使用 golang:%s 构建后端", v))
	}
	if v := in.Spec.Runtime["容器基础镜像"]; v != "" && !has(v) {
		out = append(out, fmt.Sprintf("Dockerfile 未使用基础镜像 %s", v))
	}
	return out
}

var (
	reNodeVersion = regexp.MustCompile(`node-version:\s*['"]?([^\s'"},]+)`)
	reGoVersion   = regexp.MustCompile(`go-version:\s*['"]?([^\s'"},]+)`)
)

// CheckCI 检查 CI 配置中显式写出的 Node 与 Go 版本。
func CheckCI(in Inputs) []string {
	var out []string
	for _, name := range sortedKeys(in.CI) {
		for _, c := range []struct {
			re   *regexp.Regexp
			comp string
		}{{reNodeVersion, "Node.js"}, {reGoVersion, "Go"}} {
			want := in.Spec.Runtime[c.comp]
			for _, m := range c.re.FindAllStringSubmatch(in.CI[name], -1) {
				if want != "" && m[1] != want {
					out = append(out, fmt.Sprintf("%s 中 %s 版本为 %s，第 2 章为 %s", name, c.comp, m[1], want))
				}
			}
		}
	}
	for _, name := range sortedKeys(in.CI) {
		for _, tool := range sortedKeys(in.Spec.Tools) {
			want := strings.TrimPrefix(in.Spec.Tools[tool], "v")
			re := regexp.MustCompile(regexp.QuoteMeta(tool) + `-version:\s*['"]?([^\s'"},]+)`)
			for _, m := range re.FindAllStringSubmatch(in.CI[name], -1) {
				if strings.TrimPrefix(m[1], "v") != want {
					out = append(out, fmt.Sprintf("%s 中 %s 版本为 %s，第 2 章为 %s", name, tool, m[1], in.Spec.Tools[tool]))
				}
			}
		}
	}
	return out
}
