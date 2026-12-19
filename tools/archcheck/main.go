// Command archcheck 检查 internal/ 包的依赖方向（规格第 3.3 节）与源码守卫（guards.go，ADR-474）。
// 用法：go run ./tools/archcheck（在仓库根目录）。
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
)

// layers 是规格第 3.3 节的依赖层次；只能 import 层次号更大的包。
var layers = map[string]int{
	"web": 1, "httpapi": 1, "mcpserver": 1, "oauth": 1, "auth": 1, "browser": 1, "botweb": 1,
	"registry": 2,
	"data":     3, "authz": 3, "workflow": 3, "schema": 3, "platform": 3, "files": 3, "search": 3, "assistant": 3, "federation": 3, "botchannel": 3,
	"snapshot": 4, "expr": 4,
	"store": 5, "crypto": 5, "obs": 5, "config": 5, "outbound": 5, "sandbox": 5, "httpx": 5,
	"contract": 6, "run": 6, "jsonfmt": 6,
	"brand": 7,
}

// Package 是 go list -json 输出中用到的字段。
type Package struct {
	ImportPath   string
	Imports      []string
	TestImports  []string
	XTestImports []string
}

// top 返回 internal 下的顶层包名；非 internal 包返回 ""。
func top(mod, path string) string {
	p := strings.TrimPrefix(path, mod+"/internal/")
	if p == path {
		return ""
	}
	if i := strings.IndexByte(p, '/'); i >= 0 {
		p = p[:i]
	}
	return p
}

// Check 返回全部违规描述。
func Check(mod string, pkgs []Package) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, p := range pkgs {
		from := top(mod, p.ImportPath)
		if from == "" {
			continue
		}
		fl, ok := layers[from]
		if !ok {
			add(fmt.Sprintf("%s: 未登记在第 3.3 节层次表中的包 internal/%s", p.ImportPath, from))
			continue
		}
		imps := append(append(append([]string{}, p.Imports...), p.TestImports...), p.XTestImports...)
		for _, imp := range imps {
			to := top(mod, imp)
			if to == "" || to == from {
				continue
			}
			tl, ok := layers[to]
			if !ok {
				add(fmt.Sprintf("%s: import 未登记的包 internal/%s", p.ImportPath, to))
				continue
			}
			if tl <= fl {
				add(fmt.Sprintf("%s -> %s：第 %d 层不得 import 第 %d 层（%s）", from, to, fl, tl, p.ImportPath))
			}
		}
	}
	sort.Strings(out)
	return out
}

func main() {
	modOut, err := exec.Command("go", "list", "-m").Output()
	if err != nil {
		fmt.Fprintln(os.Stderr, "go list -m:", err)
		os.Exit(2)
	}
	mod := strings.TrimSpace(string(modOut))
	raw, err := exec.Command("go", "list", "-e", "-json=ImportPath,Imports,TestImports,XTestImports", "./internal/...").Output()
	if err != nil {
		fmt.Fprintln(os.Stderr, "go list:", err)
		os.Exit(2)
	}
	var pkgs []Package
	dec := json.NewDecoder(bytes.NewReader(raw))
	for {
		var p Package
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		pkgs = append(pkgs, p)
	}
	v := Check(mod, pkgs)
	g, files, err := scanGuards(".")
	if err != nil {
		fmt.Fprintln(os.Stderr, "源码守卫:", err)
		os.Exit(2)
	}
	if v = append(v, g...); len(v) > 0 {
		for _, s := range v {
			fmt.Println(s)
		}
		os.Exit(1)
	}
	fmt.Printf("archcheck: %d 个包，依赖方向正确；%d 个文件通过源码守卫\n", len(pkgs), files)
}
