// Command versioncheck 校验规格第 2 章版本表与 go.mod、web/pnpm-lock.yaml、web/package.json、
// deploy/Dockerfile 及 CI 配置一致（第 2.7 节"CI 校验二者一致"、第 17.4 节检查阶段）。
// 用法：go run ./tools/versioncheck [-root 仓库根目录]。
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

// Run 读取仓库中的版本表与锁文件，返回全部不一致之处。
func Run(root string) ([]string, error) {
	read := func(rel string) ([]byte, error) {
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			return nil, fmt.Errorf("读取 %s: %w", rel, err)
		}
		return b, nil
	}
	var in Inputs
	md, err := read("docs/spec/02-tech-baseline.md")
	if err != nil {
		return nil, err
	}
	if in.Spec, err = ParseSpec(string(md)); err != nil {
		return nil, fmt.Errorf("解析第 2 章: %w", err)
	}
	gomod, err := read("go.mod")
	if err != nil {
		return nil, err
	}
	if in.GoMod, err = ParseGoMod(string(gomod)); err != nil {
		return nil, err
	}
	lock, err := read("web/pnpm-lock.yaml")
	if err != nil {
		return nil, err
	}
	if in.Lock, err = ParseLock(lock); err != nil {
		return nil, err
	}
	if in.PackageJSON, err = read("web/package.json"); err != nil {
		return nil, err
	}
	docker, err := read("deploy/Dockerfile")
	if err != nil {
		return nil, err
	}
	in.Dockerfile = string(docker)
	in.CI = map[string]string{}
	for _, pat := range []string{"*.yml", "*.yaml"} {
		ms, _ := filepath.Glob(filepath.Join(root, ".github", "workflows", pat))
		for _, m := range ms {
			b, err := os.ReadFile(m)
			if err != nil {
				return nil, fmt.Errorf("读取 %s: %w", m, err)
			}
			in.CI[filepath.Base(m)] = string(b)
		}
	}
	// CMake 是本地与 CI 的统一构建入口，工具版本（staticcheck/govulncheck/go-licenses）与
	// 版本相关配置也写在 CMake 脚本中，一并纳入固定版本检查。
	if b, err := os.ReadFile(filepath.Join(root, "CMakeLists.txt")); err == nil {
		in.CI["CMakeLists.txt"] = string(b)
	}
	if ms, _ := filepath.Glob(filepath.Join(root, "cmake", "*.cmake")); len(ms) > 0 {
		for _, m := range ms {
			b, err := os.ReadFile(m)
			if err != nil {
				return nil, fmt.Errorf("读取 %s: %w", m, err)
			}
			rel, _ := filepath.Rel(root, m)
			in.CI[filepath.ToSlash(rel)] = string(b)
		}
	}
	var out []string
	out = append(out, CheckGo(in)...)
	out = append(out, CheckWeb(in)...)
	out = append(out, CheckDocker(in)...)
	out = append(out, CheckCI(in)...)
	return out, nil
}

func main() {
	root := flag.String("root", ".", "仓库根目录")
	flag.Parse()
	v, err := Run(*root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "versioncheck:", err)
		os.Exit(2)
	}
	for _, s := range v {
		fmt.Println(s)
	}
	if len(v) > 0 {
		fmt.Printf("versioncheck: %d 处与第 2 章不一致\n", len(v))
		os.Exit(1)
	}
	fmt.Println("versioncheck: 版本表与锁文件一致")
}
