// Command dshfrontend 把 DSH 的前端发布产物从 node_modules 收集到 frontend/dist，供 Go 内嵌。
//
//	(cd frontend && npm install --ignore-scripts)
//	go run ./tools/dshfrontend [-node-modules frontend/node_modules] [-out frontend/dist] [-maps]
//
// 收集规则（对应 DSH packages/client/modules 的读取口径）：
//   - @deepseek-ai/dsh-web-frontend/dist → dist/web/
//   - 每个 package.json 声明了 dsh.client 的包 → dist/packages/<包名>/：
//     package.json、清单声明的图标文件、exports["./client"] 指向的 bundle、同目录的 chunk（/^client\.[A-Za-z0-9][A-Za-z0-9._-]*\.js$/，
//     排除 client.node.*）、lib/assets/**、locale/*.json；-maps 时连同 .map 一起收集
//   - 带 cordis.patch.yml 的包（bundle 与 profile 层）→ dist/bundles/<包名>/cordis.patch.yml、package.json、清单声明的图标文件、locale/*.json、docs/**、README*，
//     以及 dsh.bundle.patch 列出的其余补丁文件（如 web-app 的 presets/*.patch.yml）
//   - dist/packages/<包名>/artifact.json：该包 client bundle 在 npm 安装里的文件身份
//     （mtime/ctime/size），对应 DSH client-modules 计算 entry rev 的口径（见 DSH
//     `captureArtifactBaseline`：rev = sha1(mtimeMs, ctimeMs, size)）；跨平台无 stat
//     元数据时不写，运行时退回内容摘要
//   - dist/manifest.json：包名 → 版本、外壳来源，以及发布产物里烘死的 client build commit
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const pinnedVersion = "0.2.3-alpha.3"

var clientChunkFile = regexp.MustCompile(`^client\.[A-Za-z0-9][A-Za-z0-9._-]*\.js$`)

type manifest struct {
	Name    string          `json:"name"`
	Version string          `json:"version"`
	Icon    string          `json:"icon"`
	Exports json.RawMessage `json:"exports"`
	DSH     struct {
		Client json.RawMessage `json:"client"`
		Bundle json.RawMessage `json:"bundle"`
	} `json:"dsh"`
}

type collected struct {
	Shell    string            `json:"shell"`
	Version  string            `json:"version"`
	Packages map[string]string `json:"packages"` // 前端包：包名 → 版本
	Bundles  map[string]string `json:"bundles"`  // 带 cordis.patch.yml 的包：包名 → 版本
	// ClientCommit 是发布产物里烘死的 client build commit（DSH client-modules 的
	// Host lib 里 `const commit = "<sha>"`，源码里是构建期的
	// `process.env.DSH_CLIENT_COMMIT_HASH`）。
	ClientCommit string `json:"clientCommit,omitempty"`
}

// artifactRecord 是 dist/packages/<包名>/artifact.json 的内容：某个 client bundle
// 在 npm 安装里的文件身份。DSH 用 (mtimeMs, ctimeMs, size) 计算 entry rev，这里记录
// 秒+纳秒，运行期按 DSH/libuv 同样的算式换算成毫秒浮点。
type artifactRecord struct {
	// Path is the bundle path relative to the package root (`exports["./client"]`).
	Path string `json:"path"`
	// MTime and CTime are [seconds, nanoseconds].
	MTime [2]int64 `json:"mtime"`
	CTime [2]int64 `json:"ctime"`
	Size  int64    `json:"size"`
}

func main() {
	nodeModules := flag.String("node-modules", "frontend/node_modules", "npm 安装目录")
	out := flag.String("out", "frontend/dist", "输出目录")
	maps := flag.Bool("maps", false, "同时收集 source map（体积更大，便于调试）")
	flag.Parse()

	check(cleanOut(*out))
	result := collected{Version: pinnedVersion, Packages: map[string]string{}, Bundles: map[string]string{}}

	shell := filepath.Join(*nodeModules, "@deepseek-ai", "dsh-web-frontend")
	shellManifest, err := readManifest(filepath.Join(shell, "package.json"))
	check(err)
	if shellManifest.Version != pinnedVersion {
		fail("dsh-web-frontend 版本是 %s，期望 %s", shellManifest.Version, pinnedVersion)
	}
	check(copyTree(filepath.Join(shell, "dist"), filepath.Join(*out, "web"), func(rel string) bool {
		return *maps || !strings.HasSuffix(rel, ".map")
	}))
	result.Shell = shellManifest.Name + "@" + shellManifest.Version

	pkgDirs, err := packageDirs(*nodeModules)
	check(err)
	for _, dir := range pkgDirs {
		m, err := readManifest(filepath.Join(dir, "package.json"))
		if err != nil || m.Name == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, "cordis.patch.yml")); err == nil {
			dst := filepath.Join(*out, "bundles", filepath.FromSlash(m.Name))
			check(copyFile(filepath.Join(dir, "cordis.patch.yml"), filepath.Join(dst, "cordis.patch.yml")))
			check(copyFile(filepath.Join(dir, "package.json"), filepath.Join(dst, "package.json")))
			copyManifestIcon(dir, dst, m)
			// Every file dsh.bundle.patch names (web-app also lists presets/*.patch.yml).
			for _, rel := range bundlePatchFiles(m) {
				if rel == "./cordis.patch.yml" || rel == "cordis.patch.yml" {
					continue
				}
				check(copyFile(filepath.Join(dir, filepath.FromSlash(rel)), filepath.Join(dst, filepath.FromSlash(rel))))
			}
			// Display metadata and the detail document the plugin manager reads
			// for a bundle (DSH: package `./locale/*.json`, `meta.detail` under
			// docs/, otherwise the README) — an optional bundle switched off in
			// the list still shows its localized title, description and detail.
			for _, sub := range []string{"locale", "docs"} {
				src := filepath.Join(dir, sub)
				if _, err := os.Stat(src); err == nil {
					check(copyTree(src, filepath.Join(dst, sub), func(string) bool { return true }))
				}
			}
			if readmes, err := filepath.Glob(filepath.Join(dir, "README*")); err == nil {
				for _, readme := range readmes {
					check(copyFile(readme, filepath.Join(dst, filepath.Base(readme))))
				}
			}
			result.Bundles[m.Name] = m.Version
		}
		if !declaresClient(m) {
			continue
		}
		clientRel, err := clientExport(m)
		check(err)
		dst := filepath.Join(*out, "packages", filepath.FromSlash(m.Name))
		check(copyFile(filepath.Join(dir, "package.json"), filepath.Join(dst, "package.json")))
		copyManifestIcon(dir, dst, m)
		clientPath := filepath.Join(dir, filepath.FromSlash(clientRel))
		check(copyFile(clientPath, filepath.Join(dst, filepath.FromSlash(clientRel))))
		clientDir := filepath.Dir(clientPath)
		entries, err := os.ReadDir(clientDir)
		check(err)
		for _, e := range entries {
			name := e.Name()
			base := strings.TrimSuffix(name, ".map")
			isMap := base != name
			if e.IsDir() || !clientChunkFile.MatchString(base) || strings.HasPrefix(base, "client.node.") {
				continue
			}
			if isMap && !*maps {
				continue
			}
			check(copyFile(filepath.Join(clientDir, name), filepath.Join(dst, filepath.Dir(filepath.FromSlash(clientRel)), name)))
		}
		if *maps {
			if _, err := os.Stat(clientPath + ".map"); err == nil {
				check(copyFile(clientPath+".map", filepath.Join(dst, filepath.FromSlash(clientRel)+".map")))
			}
		}
		for _, sub := range []string{"lib/assets", "locale"} {
			src := filepath.Join(dir, filepath.FromSlash(sub))
			if _, err := os.Stat(src); err == nil {
				check(copyTree(src, filepath.Join(dst, filepath.FromSlash(sub)), func(string) bool { return true }))
			}
		}
		// The bundle's package-relative identity, in DSH client-modules' rev shape.
		if identity, ok := artifactIdentity(clientPath); ok {
			identity.Path = path.Clean(filepath.ToSlash(clientRel))
			data, err := json.MarshalIndent(identity, "", "  ")
			check(err)
			check(os.WriteFile(filepath.Join(dst, "artifact.json"), append(data, '\n'), 0o644))
		}
		result.Packages[m.Name] = m.Version
	}

	result.ClientCommit = clientBuildCommit(filepath.Join(*nodeModules, "@deepseek-ai", "dsh-client-modules", "lib", "index.js"))

	data, err := json.MarshalIndent(result, "", "  ")
	check(err)
	check(os.WriteFile(filepath.Join(*out, "manifest.json"), append(data, '\n'), 0o644))
	check(os.WriteFile(filepath.Join(*out, ".keep"), nil, 0o644))

	mismatched := []string{}
	for name, v := range result.Packages {
		if strings.HasPrefix(name, "@deepseek-ai/dsh-") && v != pinnedVersion {
			mismatched = append(mismatched, name+"@"+v)
		}
	}
	sort.Strings(mismatched)
	fmt.Printf("shell %s · %d client packages · %d bundles → %s\n", result.Shell, len(result.Packages), len(result.Bundles), *out)
	if len(mismatched) > 0 {
		fail("版本不是 %s 的前端包：%s", pinnedVersion, strings.Join(mismatched, ", "))
	}
}

// copyManifestIcon 收集包清单声明的图标文件。DSH 的插件元信息（app-boot 的
// `iconOf`）按清单里的相对路径读包目录里的图标，读不到就把整条元信息报成
// "icon must be a regular file"——所以清单有的图标必须一起收进产物。
// 清单写出绝对路径、带 scheme 或跳出包目录的值由运行时拒绝，这里按同一口径跳过。
func copyManifestIcon(dir, dst string, m manifest) {
	declared := strings.TrimSpace(m.Icon)
	if declared == "" || filepath.IsAbs(declared) || path.IsAbs(declared) {
		return
	}
	if strings.Contains(declared, ":") {
		return
	}
	rel := path.Clean(filepath.ToSlash(declared))
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return
	}
	src := filepath.Join(dir, filepath.FromSlash(rel))
	if info, err := os.Stat(src); err != nil || !info.Mode().IsRegular() {
		fmt.Fprintf(os.Stderr, "dshfrontend: %s: 清单声明的图标 %s 不是普通文件，未收集\n", m.Name, declared)
		return
	}
	if err := copyFile(src, filepath.Join(dst, filepath.FromSlash(rel))); err != nil {
		fail("%v", err)
	}
}

func declaresClient(m manifest) bool {
	if len(m.DSH.Client) == 0 || string(m.DSH.Client) == "null" {
		return false
	}
	var decl struct {
		Platform string `json:"platform"`
	}
	if err := json.Unmarshal(m.DSH.Client, &decl); err != nil {
		return false
	}
	return decl.Platform == "web"
}

// clientExport 解析 exports["./client"]：字符串，或带字符串 default 的一层条件对象（同 DSH clientExportOf）。
func clientExport(m manifest) (string, error) {
	var exports map[string]json.RawMessage
	if err := json.Unmarshal(m.Exports, &exports); err != nil {
		return "", fmt.Errorf("%s: exports 不是对象", m.Name)
	}
	raw, ok := exports["./client"]
	if !ok {
		return "", fmt.Errorf("%s declares dsh.client but exports no \"./client\" bundle", m.Name)
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return path.Clean(s), nil
	}
	var cond struct {
		Default string `json:"default"`
	}
	if json.Unmarshal(raw, &cond) == nil && cond.Default != "" {
		return path.Clean(cond.Default), nil
	}
	return "", fmt.Errorf(`%s exports["./client"] must be a string or an object with a string default`, m.Name)
}

// packageDirs 列出 node_modules 顶层与嵌套 node_modules 里的所有包目录（去重，按真实路径）。
func packageDirs(root string) ([]string, error) {
	seen := map[string]bool{}
	var dirs []string
	var walk func(nm string) error
	walk = func(nm string) error {
		entries, err := os.ReadDir(nm)
		if err != nil {
			return nil
		}
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			full := filepath.Join(nm, name)
			if strings.HasPrefix(name, "@") {
				scoped, err := os.ReadDir(full)
				if err != nil {
					continue
				}
				for _, s := range scoped {
					if err := visit(filepath.Join(full, s.Name()), seen, &dirs, walk); err != nil {
						return err
					}
				}
				continue
			}
			if err := visit(full, seen, &dirs, walk); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(root); err != nil {
		return nil, err
	}
	sort.Strings(dirs)
	return dirs, nil
}

func visit(dir string, seen map[string]bool, dirs *[]string, walk func(string) error) error {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || seen[real] {
		return nil
	}
	seen[real] = true
	if _, err := os.Stat(filepath.Join(real, "package.json")); err == nil {
		*dirs = append(*dirs, real)
	}
	return walk(filepath.Join(real, "node_modules"))
}

func readManifest(p string) (manifest, error) {
	var m manifest
	data, err := os.ReadFile(p)
	if err != nil {
		return m, err
	}
	err = json.Unmarshal(data, &m)
	return m, err
}

func cleanOut(out string) error {
	if err := os.RemoveAll(out); err != nil {
		return err
	}
	return os.MkdirAll(out, 0o755)
}

// clientBuildCommitRead extracts the client build commit from the published
// client-modules Host artifact: its build fixed `process.env.DSH_CLIENT_COMMIT_HASH`
// into `const commit = "<sha>"` (DSH client-modules' release identity).
var clientBuildCommitPattern = regexp.MustCompile(`\bconst commit = "([0-9a-f]{7,40})"`)

func clientBuildCommit(libPath string) string {
	data, err := os.ReadFile(libPath)
	if err != nil {
		return ""
	}
	match := clientBuildCommitPattern.FindSubmatch(data)
	if match == nil {
		return ""
	}
	return string(match[1])
}

func copyTree(src, dst string, keep func(rel string) bool) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() || !keep(filepath.ToSlash(rel)) {
			return nil
		}
		return copyFile(p, filepath.Join(dst, rel))
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func check(err error) {
	if err != nil {
		fail("%v", err)
	}
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "dshfrontend: "+format+"\n", args...)
	os.Exit(1)
}

// bundlePatchFiles lists the package-relative files of dsh.bundle.patch (a string or a list).
func bundlePatchFiles(m manifest) []string {
	if len(m.DSH.Bundle) == 0 {
		return nil
	}
	var bundle struct {
		Patch json.RawMessage `json:"patch"`
	}
	if json.Unmarshal(m.DSH.Bundle, &bundle) != nil || len(bundle.Patch) == 0 {
		return nil
	}
	var one string
	if json.Unmarshal(bundle.Patch, &one) == nil {
		return []string{one}
	}
	var list []string
	_ = json.Unmarshal(bundle.Patch, &list)
	return list
}
