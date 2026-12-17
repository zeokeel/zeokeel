// Command notices 生成发布包中的 THIRD_PARTY_NOTICES（规格第 2.5 节、第 17.5 节）：
// 编入 zeokeel 二进制的 Go 模块、打包进内嵌前端资源的 npm 运行时依赖、随平台分发的 jieba 词典。
//
// 用法（仓库根目录，需要已执行 pnpm install 与 go mod download）：
//
//	go run ./tools/notices -o dist/THIRD_PARTY_NOTICES
//
// 输出只取决于 go.mod、pnpm 锁文件与依赖内容，不含时间戳，满足可复现构建。
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/goccy/go-yaml"
)

// GoModule 是编入二进制的一个 Go 模块。
type GoModule struct {
	Path, Version, Dir string
}

type listModule struct {
	Path, Version, Dir string
	Main               bool
	Replace            *listModule
}

// ParseGoList 解析 go list -deps -json 的输出，返回去重、排序后的非主模块。
func ParseGoList(data []byte) ([]GoModule, error) {
	seen := map[string]GoModule{}
	dec := json.NewDecoder(bytes.NewReader(data))
	for {
		var p struct {
			Standard bool
			Module   *listModule
		}
		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("解析 go list 输出: %w", err)
		}
		if p.Standard || p.Module == nil || p.Module.Main {
			continue
		}
		m := p.Module
		if m.Replace != nil {
			m = m.Replace
		}
		seen[m.Path] = GoModule{Path: m.Path, Version: m.Version, Dir: m.Dir}
	}
	out := make([]GoModule, 0, len(seen))
	for _, m := range seen {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

var reLicenseName = regexp.MustCompile(`(?i)^(LICEN[CS]E|COPYING|NOTICE)([-_.].*)?$`)

// LicenseFiles 返回目录顶层的许可证与 NOTICE 文件名（按字节序排序）。
func LicenseFiles(dir string) ([]string, error) {
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range es {
		if e.IsDir() || !reLicenseName.MatchString(e.Name()) {
			continue
		}
		switch strings.ToLower(filepath.Ext(e.Name())) {
		case ".go", ".js", ".cjs", ".mjs", ".ts", ".json", ".html", ".yml", ".yaml":
			continue // 源码或配置，不是许可证文本
		}
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out, nil
}

// WebPackage 是前端的一个运行时依赖。
type WebPackage struct {
	Name, Version string
}

type lockDep struct {
	Version string `yaml:"version"`
}

type lockFile struct {
	Importers map[string]struct {
		Dependencies map[string]lockDep `yaml:"dependencies"`
	} `yaml:"importers"`
	Snapshots map[string]struct {
		Dependencies map[string]string `yaml:"dependencies"`
	} `yaml:"snapshots"`
}

// WebRuntimeDeps 从 pnpm 锁文件计算某个工作区（如 apps/console）的运行时依赖闭包：
// 只沿 dependencies（不含 devDependencies 与 optionalDependencies），workspace 链接递归展开。
func WebRuntimeDeps(lock []byte, importer string) ([]WebPackage, error) {
	var lf lockFile
	lf.Importers = map[string]struct {
		Dependencies map[string]lockDep `yaml:"dependencies"`
	}{}
	lf.Snapshots = map[string]struct {
		Dependencies map[string]string `yaml:"dependencies"`
	}{}
	dec := yaml.NewDecoder(bytes.NewReader(lock))
	for {
		var d lockFile
		if err := dec.Decode(&d); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("解析 pnpm 锁文件: %w", err)
		}
		for k, v := range d.Importers {
			if len(v.Dependencies) > 0 || lf.Importers[k].Dependencies == nil {
				lf.Importers[k] = v
			}
		}
		for k, v := range d.Snapshots {
			lf.Snapshots[k] = v
		}
	}
	if _, ok := lf.Importers[importer]; !ok {
		return nil, fmt.Errorf("pnpm 锁文件中没有工作区 %s", importer)
	}
	pkgs := map[string]WebPackage{}
	visitedImp := map[string]bool{}
	visitedSnap := map[string]bool{}
	var walkSnap func(name, ver string) error
	walkSnap = func(name, ver string) error {
		key := name + "@" + ver
		if visitedSnap[key] {
			return nil
		}
		visitedSnap[key] = true
		base, _, _ := strings.Cut(ver, "(")
		pkgs[name+"@"+base] = WebPackage{Name: name, Version: base}
		s, ok := lf.Snapshots[key]
		if !ok {
			return fmt.Errorf("pnpm 锁文件 snapshots 中没有 %s", key)
		}
		for _, n := range sortedKeys(s.Dependencies) {
			if err := walkSnap(n, s.Dependencies[n]); err != nil {
				return err
			}
		}
		return nil
	}
	var walkImp func(imp string) error
	walkImp = func(imp string) error {
		if visitedImp[imp] {
			return nil
		}
		visitedImp[imp] = true
		deps := lf.Importers[imp].Dependencies
		for _, n := range sortedKeys(deps) {
			v := deps[n].Version
			if link, ok := strings.CutPrefix(v, "link:"); ok {
				if err := walkImp(path.Join(imp, link)); err != nil {
					return err
				}
				continue
			}
			if err := walkSnap(n, v); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walkImp(importer); err != nil {
		return nil, err
	}
	out := make([]WebPackage, 0, len(pkgs))
	for _, k := range sortedKeys(pkgs) {
		out = append(out, pkgs[k])
	}
	return out, nil
}

func sortedKeys[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// PnpmPackageDir 在 node_modules/.pnpm 中找到包的安装目录。
func PnpmPackageDir(nodeModules, name, version string) (string, error) {
	prefix := strings.ReplaceAll(name, "/", "+") + "@" + version
	es, err := os.ReadDir(filepath.Join(nodeModules, ".pnpm"))
	if err != nil {
		return "", err
	}
	for _, e := range es { // ReadDir 已按名称排序
		n := e.Name()
		if n != prefix && !strings.HasPrefix(n, prefix+"_") {
			continue
		}
		d := filepath.Join(nodeModules, ".pnpm", n, "node_modules", filepath.FromSlash(name))
		if _, err := os.Stat(filepath.Join(d, "package.json")); err == nil {
			return d, nil
		}
	}
	return "", fmt.Errorf("node_modules 中未安装 %s@%s（先执行 pnpm install）", name, version)
}

// File 是一个许可证或 NOTICE 文件。
type File struct {
	Name, Text string
}

// Notice 是一个第三方组件的声明。
type Notice struct {
	Section       string // go | web | data
	Name, Version string
	License       string // 已知时填写（npm 的 license 字段、词典的 MIT）
	Files         []File
}

func readFiles(dir string, names []string) ([]File, error) {
	var out []File
	for _, n := range names {
		b, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			return nil, err
		}
		out = append(out, File{Name: n, Text: string(b)})
	}
	return out, nil
}

// Build 汇总全部声明。goList 是 `go list -deps -tags ne -json ./cmd/zeokeel` 的输出。
func Build(root string, goList []byte) ([]Notice, error) {
	var out []Notice
	var errs []error
	mods, err := ParseGoList(goList)
	if err != nil {
		return nil, err
	}
	for _, m := range mods {
		names, err := LicenseFiles(m.Dir)
		if err == nil && len(names) == 0 {
			err = errors.New("模块目录中没有许可证文件")
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("go 模块 %s %s: %w", m.Path, m.Version, err))
			continue
		}
		fs, err := readFiles(m.Dir, names)
		if err != nil {
			errs = append(errs, fmt.Errorf("go 模块 %s: %w", m.Path, err))
			continue
		}
		out = append(out, Notice{Section: "go", Name: m.Path, Version: m.Version, Files: fs})
	}

	lock, err := os.ReadFile(filepath.Join(root, "web", "pnpm-lock.yaml"))
	if err != nil {
		return nil, fmt.Errorf("读取 pnpm 锁文件: %w", err)
	}
	pkgs, err := WebRuntimeDeps(lock, "apps/console")
	if err != nil {
		return nil, err
	}
	nm := filepath.Join(root, "web", "node_modules")
	for _, p := range pkgs {
		dir, err := PnpmPackageDir(nm, p.Name, p.Version)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		var pj struct {
			License json.RawMessage `json:"license"`
		}
		if b, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
			_ = json.Unmarshal(b, &pj)
		}
		lic := licenseField(pj.License)
		names, _ := LicenseFiles(dir)
		if lic == "" && len(names) == 0 {
			errs = append(errs, fmt.Errorf("npm 包 %s@%s 既无 license 字段也无许可证文件", p.Name, p.Version))
			continue
		}
		fs, err := readFiles(dir, names)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out = append(out, Notice{Section: "web", Name: p.Name, Version: p.Version, License: lic, Files: fs})
	}

	dict, err := os.ReadFile(filepath.Join(root, "dict", "LICENSE"))
	if err != nil {
		errs = append(errs, fmt.Errorf("读取 jieba 词典许可证 dict/LICENSE: %w", err))
	} else {
		out = append(out, Notice{Section: "data", Name: "jieba 词典 dict/dict.txt（来自 https://github.com/fxsjy/jieba）", License: "MIT", Files: []File{{Name: "dict/LICENSE", Text: string(dict)}}})
	}
	return out, errors.Join(errs...)
}

func licenseField(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var o struct{ Type string }
	if json.Unmarshal(raw, &o) == nil {
		return o.Type
	}
	return ""
}

var sectionTitle = map[string]string{
	"go":   "一、后端：编入 zeokeel 二进制的 Go 模块",
	"web":  "二、前端：打包进内嵌前端资源的 npm 运行时依赖",
	"data": "三、数据文件",
}

// Render 以纯文本输出 THIRD_PARTY_NOTICES。
func Render(w io.Writer, ns []Notice) error {
	bw := bufio.NewWriter(w)
	rule := strings.Repeat("=", 80)
	thin := strings.Repeat("-", 80)
	fmt.Fprintln(bw, "THIRD_PARTY_NOTICES")
	fmt.Fprintln(bw)
	fmt.Fprintln(bw, "本产品包含以下第三方组件。本文件由 tools/notices 自动生成（规格第 2.5 节），请勿手工修改。")
	section := ""
	for _, n := range ns {
		if n.Section != section {
			section = n.Section
			fmt.Fprintln(bw)
			fmt.Fprintln(bw, rule)
			fmt.Fprintln(bw, sectionTitle[section])
			fmt.Fprintln(bw, rule)
		}
		fmt.Fprintln(bw)
		title := n.Name
		if n.Version != "" {
			title += " " + n.Version
		}
		fmt.Fprintln(bw, title)
		if n.License != "" {
			fmt.Fprintln(bw, "许可证："+n.License)
		}
		if len(n.Files) == 0 {
			fmt.Fprintln(bw, "（包内未附许可证文件，以上为其声明的许可证）")
		}
		for _, f := range n.Files {
			fmt.Fprintln(bw, thin)
			fmt.Fprintln(bw, f.Name+"：")
			fmt.Fprintln(bw)
			fmt.Fprintln(bw, strings.TrimRight(strings.ReplaceAll(f.Text, "\r\n", "\n"), "\n"))
		}
	}
	return bw.Flush()
}

func main() {
	root := flag.String("root", ".", "仓库根目录")
	outPath := flag.String("o", "THIRD_PARTY_NOTICES", "输出文件；- 表示标准输出")
	flag.Parse()
	cmd := exec.Command("go", "list", "-deps", "-tags", "ne", "-json=ImportPath,Standard,Module", "./cmd/zeokeel")
	cmd.Dir = *root
	cmd.Stderr = os.Stderr
	goList, err := cmd.Output()
	if err != nil {
		fmt.Fprintln(os.Stderr, "notices: go list:", err)
		os.Exit(2)
	}
	ns, err := Build(*root, goList)
	if err != nil {
		fmt.Fprintln(os.Stderr, "notices:", err)
		os.Exit(1)
	}
	var w io.Writer = os.Stdout
	if *outPath != "-" {
		if err := os.MkdirAll(filepath.Dir(*outPath), 0o755); err != nil {
			fmt.Fprintln(os.Stderr, "notices:", err)
			os.Exit(2)
		}
		f, err := os.Create(*outPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "notices:", err)
			os.Exit(2)
		}
		defer f.Close()
		w = f
	}
	if err := Render(w, ns); err != nil {
		fmt.Fprintln(os.Stderr, "notices:", err)
		os.Exit(2)
	}
}
