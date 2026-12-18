// brandapply 把品牌源目录中的标识同步到全仓（OEM / 白标改名工具）。
//
// 用法（仓库根目录）：
//
//	go run ./tools/brandapply            # 按 brands/official/brand.json 应用标识改名（相对 brand.applied.json）
//	go run ./tools/brandapply -dry-run   # 只列出将改动的文件与路径
//
// 工作流（详见 brands/README.md、ADR-449）：
//  1. 修改品牌源目录（默认 brands/official）brand.json 的 id（小写机器标识，如 acme）与 name（展示名/头前缀，
//     Pascal 风格，如 Acme）；
//  2. 运行本工具：以主仓库 brand.applied.json 记录的上一次身份为旧值，对全部受版本控制的文本文件与路径做一致性替换
//     （旧小写 id → 新 id、旧全大写 → 新全大写、旧展示名 → 新展示名），同步迁移校验和兼容表，更新 brand.applied.json；
//  3. 按输出提示运行 CMake（重建品牌生成数据、pnpm workspace 链接、前端产物与 mcpapp），再跑测试。
//
// 技术标识由品牌目录派生：id → 二进制/目录/包作用域/环境变量前缀/DB 角色与库名/会话变量/DSL 扩展键/调用命名空间/
// 导出包格式/密封前缀/事件 scheme/指标前缀/配置与路径；name → HTTP 头前缀与签名头。运行时代码（internal/brand
// 包、前端 @zeokeel/brand）直接读取构建期生成的品牌数据，静态配置/迁移/文档/测试由本工具一次性替换。
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type identity struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	APIGroup string `json:"apiGroup,omitempty"` // DSL API 组名（ADR-456）；旧的 applied.json 可能没有
}

type options struct {
	Root        string
	BrandDir    string
	AppliedFile string
	DryRun      bool
	NoGen       bool
	NoInstall   bool
	SkipChecks  bool
}

var (
	idRe   = regexp.MustCompile(`^[a-z][a-z0-9]{1,23}$`)
	nameRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*$`)
)

// 不参与替换的目录（构建产物/缓存/依赖；git ls-files 通常已排除，回退遍历时排除）。
var skipDirs = map[string]bool{
	".git": true, "node_modules": true, ".turbo": true, "tmp": true, "dist": true, "build": true, ".pnpm-store": true,
	"playwright-report": true, "test-results": true, "blob-report": true, ".idea": true, ".vscode": true,
}

func main() {
	var o options
	flag.StringVar(&o.Root, "root", ".", "仓库根目录")
	flag.StringVar(&o.BrandDir, "brand-dir", "brands/official", "品牌源目录（相对 root）")
	flag.StringVar(&o.AppliedFile, "applied", "brand.applied.json", "已应用身份文件（相对 root）")
	flag.BoolVar(&o.DryRun, "dry-run", false, "只显示将变更的文件/路径，不写入")
	flag.BoolVar(&o.NoGen, "no-gen", false, "不运行 dslschema 重新生成 schema，也不运行 brandassets 重新派生品牌图形")
	flag.BoolVar(&o.NoInstall, "no-install", false, "不运行 pnpm install --offline")
	flag.Parse()
	if err := run(o); err != nil {
		fmt.Fprintln(os.Stderr, "brand-apply 失败：", err)
		os.Exit(1)
	}
}

func run(o options) error {
	root, err := filepath.Abs(o.Root)
	if err != nil {
		return err
	}
	brandDir := o.BrandDir
	if !filepath.IsAbs(brandDir) {
		brandDir = filepath.Join(root, brandDir)
	}
	var target, applied identity
	if err := readJSON(filepath.Join(brandDir, "brand.json"), &target); err != nil {
		return fmt.Errorf("读取 brand.json: %w", err)
	}
	appliedPath := o.AppliedFile
	if appliedPath == "" {
		appliedPath = "brand.applied.json"
	}
	if !filepath.IsAbs(appliedPath) {
		appliedPath = filepath.Join(root, appliedPath)
	}
	if err := readJSON(appliedPath, &applied); err != nil {
		return fmt.Errorf("读取品牌已应用身份: %w", err)
	}
	if applied.ID == "" || applied.Name == "" {
		return errors.New("brand.applied.json 缺少 id 或 name（首次使用请写入当前仓库已应用的品牌标识）")
	}
	if !idRe.MatchString(target.ID) {
		return fmt.Errorf("brand.name/id：id %q 必须匹配 %s（小写字母开头、2–24 位小写字母或数字）", target.ID, idRe)
	}
	if !nameRe.MatchString(target.Name) {
		return fmt.Errorf("brand.name/id：name %q 必须为字母数字（Pascal 风格，用于 HTTP 头前缀）", target.Name)
	}
	if target.ID == applied.ID && target.Name == applied.Name && target.APIGroup == applied.APIGroup {
		fmt.Printf("品牌标识未变化（id=%s name=%s apiGroup=%s）；无需重写。\n", target.ID, target.Name, target.APIGroup)
		return nil
	}
	rep := newReplacer(applied, target)

	files, err := listFiles(root)
	if err != nil {
		return err
	}
	// 1) 先记录改名前的平台库迁移校验和（供 migrate_legacy.go 兼容旧品牌库原地升级）。
	legacy := migrationChecksums(root, files)
	appliedRel, _ := filepath.Rel(root, appliedPath)
	appliedRel = filepath.ToSlash(appliedRel)
	// 2) 文本替换（跳过 brand.applied.json，最后写入新值）。
	var changedFiles []string
	for _, rel := range files {
		if rel == appliedRel {
			continue
		}
		abs := filepath.Join(root, rel)
		b, err := os.ReadFile(abs)
		if err != nil {
			continue
		}
		if isBinary(b) {
			continue
		}
		next := rep.Replace(string(b))
		if next == string(b) {
			continue
		}
		changedFiles = append(changedFiles, rel)
		if !o.DryRun {
			info, _ := os.Stat(abs)
			mode := os.FileMode(0o644)
			if info != nil {
				mode = info.Mode().Perm()
			}
			if err := os.WriteFile(abs, []byte(next), mode); err != nil {
				return fmt.Errorf("写入 %s: %w", rel, err)
			}
		}
	}
	// 3) 路径改名（先目录、后文件）。
	renamed, err := renamePaths(root, files, rep, o.DryRun)
	if err != nil {
		return err
	}
	if o.DryRun {
		fmt.Printf("[dry-run] 将修改 %d 个文件、重命名 %d 个路径：\n", len(changedFiles), len(renamed))
		for _, p := range renamed {
			fmt.Println("  rename", p)
		}
		for _, p := range changedFiles {
			fmt.Println("  update", p)
		}
		return nil
	}
	// 4) 迁移校验和兼容表（用改名前的迁移文件哈希）。
	if len(legacy) > 0 {
		if err := writeLegacyChecksums(root, legacy); err != nil {
			return err
		}
	}
	// 5) applied.json 记录新身份（含 shortName 供后续参考）。
	appliedOut := map[string]string{"id": target.ID, "name": target.Name, "shortName": target.Name, "apiGroup": target.APIGroup}
	for _, k := range []string{"shortName", "tagline", "subTagline"} {
		var m map[string]any
		if readJSON(filepath.Join(brandDir, "brand.json"), &m) == nil {
			if v, ok := m[k].(string); ok && v != "" {
				appliedOut[k] = v
			}
		}
	}
	b, _ := json.MarshalIndent(appliedOut, "", "  ")
	if err := os.WriteFile(appliedPath, append(b, '\n'), 0o644); err != nil {
		return err
	}
	// 6) 重新生成 DSL schema（源文件里的 x-<id>-* 等已替换；生成器按 Go 常量重算）。
	if !o.NoGen {
		if err := runCmd(root, "go", "run", "./tools/dslschema"); err != nil {
			return fmt.Errorf("重新生成 DSL schema: %w", err)
		}
		outDir := filepath.Join(root, "build", "brand", filepath.Base(brandDir))
		if err := runCmd(root, "go", "run", "./tools/brandassets", "-brand-dir", brandDir, "-out-dir", outDir); err != nil {
			return fmt.Errorf("重新派生品牌图形: %w", err)
		}
	}
	if !o.NoInstall {
		if _, err := os.Stat(filepath.Join(root, "web", "pnpm-workspace.yaml")); err == nil {
			if err := runCmd(filepath.Join(root, "web"), "pnpm", "install", "--offline"); err != nil {
				return fmt.Errorf("刷新 web workspace 链接: %w", err)
			}
		}
	}
	fmt.Printf("已应用品牌标识：%s (%s) → %s (%s)\n", applied.ID, applied.Name, target.ID, target.Name)
	fmt.Printf("修改 %d 个文件，重命名 %d 个路径，写入 %d 条旧迁移校验和。\n", len(changedFiles), len(renamed), len(legacy))
	fmt.Println("下一步：")
	fmt.Println("  1. 如需换 logo：替换品牌源目录的 logo.svg 与 logo-dark.svg（只允许底色不同），重新运行 CMake 配置/构建即可派生全部图形；不要手改派生产物；")
	fmt.Println("  2. cmake --build build --target build（重建品牌生成数据、前端产物、internal/web/mcpapp 与 bin/" + target.ID + "）；")
	fmt.Println("  3. cmake --build build --target check-go check-web test。")
	fmt.Println("  4. 浏览器扩展 browser-extension/ 的 manifest/图标/弹窗与部署镜像/环境变量（ZEOKEEL_* → 新前缀）请按品牌名同步检查。")
	return nil
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// newReplacer 生成同时替换的规则：API 组名（含反转形式）、展示名、全大写 id、小写 id
// （按旧 token 长度降序，避免短 token 抢先；组名含 id，必须先于 id 替换）。
func newReplacer(old, next identity) *strings.Replacer {
	pairs := []struct{ old, new string }{
		{old.Name, next.Name},
		{strings.ToUpper(old.ID), strings.ToUpper(next.ID)},
		{old.ID, next.ID},
	}
	if old.APIGroup != "" && next.APIGroup != "" {
		pairs = append(pairs,
			struct{ old, new string }{old.APIGroup, next.APIGroup},
			struct{ old, new string }{reverseDNS(old.APIGroup), reverseDNS(next.APIGroup)})
	}
	sort.SliceStable(pairs, func(i, j int) bool { return len(pairs[i].old) > len(pairs[j].old) })
	var args []string
	seen := map[string]bool{}
	for _, p := range pairs {
		if p.old == "" || seen[p.old] {
			continue
		}
		seen[p.old] = true
		args = append(args, p.old, p.new)
	}
	return strings.NewReplacer(args...)
}

func isBinary(b []byte) bool {
	n := len(b)
	if n > 8000 {
		n = 8000
	}
	for _, c := range b[:n] {
		if c == 0 {
			return true
		}
	}
	return false
}

// listFiles 返回受版本控制的文件（相对 root 的 slash 路径）；非 git 仓库回退为目录遍历（跳过产物/依赖目录）。
func listFiles(root string) ([]string, error) {
	cmd := exec.Command("git", "-C", root, "ls-files", "-z")
	if out, err := cmd.Output(); err == nil {
		var files []string
		for _, s := range strings.Split(string(out), "\x00") {
			if s == "" {
				continue
			}
			if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(s))); err == nil {
				files = append(files, s)
			}
		}
		sort.Strings(files)
		return files, nil
	}
	var files []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if skipDirs[name] || filepath.ToSlash(p) == filepath.ToSlash(filepath.Join(root, "internal/web/dist")) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	sort.Strings(files)
	return files, err
}

// renamePaths 对路径做同名替换：先重命名顶层受影响目录，再处理目录外的文件。
func renamePaths(root string, files []string, rep *strings.Replacer, dry bool) ([]string, error) {
	type move struct{ from, to string }
	dirSet := map[string]string{}
	for _, rel := range files {
		dir := filepath.ToSlash(filepath.Dir(rel))
		for dir != "." && dir != "/" {
			if nd := rep.Replace(dir); nd != dir {
				dirSet[dir] = nd
			}
			dir = filepath.ToSlash(filepath.Dir(dir))
		}
	}
	dirs := make([]move, 0, len(dirSet))
	for f, t := range dirSet {
		dirs = append(dirs, move{f, t})
	}
	// 浅目录优先；父目录改名成功后子目录无需单独移动。
	sort.Slice(dirs, func(i, j int) bool {
		di, dj := strings.Count(dirs[i].from, "/"), strings.Count(dirs[j].from, "/")
		if di != dj {
			return di < dj
		}
		return dirs[i].from < dirs[j].from
	})
	var done []string
	movedDirs := []move{}
	for _, m := range dirs {
		covered := false
		for _, md := range movedDirs {
			if strings.HasPrefix(m.from+"/", md.from+"/") {
				covered = true
				break
			}
		}
		if covered {
			continue
		}
		src, dst := filepath.Join(root, filepath.FromSlash(m.from)), filepath.Join(root, filepath.FromSlash(m.to))
		if _, err := os.Stat(src); err != nil {
			continue
		}
		done = append(done, m.from+" -> "+m.to)
		movedDirs = append(movedDirs, m)
		if !dry {
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return nil, err
			}
			if err := os.Rename(src, dst); err != nil {
				return nil, fmt.Errorf("重命名目录 %s: %w", m.from, err)
			}
		}
	}
	// 文件改名（跳过已在被移动目录内的文件）。
	for _, rel := range files {
		nrel := rep.Replace(rel)
		if nrel == rel {
			continue
		}
		inMovedDir := false
		for _, md := range movedDirs {
			if strings.HasPrefix(rel+"/", md.from+"/") {
				inMovedDir = true
				break
			}
		}
		if inMovedDir {
			continue
		}
		src, dst := filepath.Join(root, filepath.FromSlash(rel)), filepath.Join(root, filepath.FromSlash(nrel))
		if _, err := os.Stat(src); err != nil {
			continue
		}
		done = append(done, rel+" -> "+nrel)
		if !dry {
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return nil, err
			}
			if err := os.Rename(src, dst); err != nil {
				return nil, fmt.Errorf("重命名文件 %s: %w", rel, err)
			}
		}
	}
	return done, nil
}

// migrationChecksums 计算迁移文件当前（改名前的）SHA-256，用于旧品牌数据库的校验和兼容表。
func migrationChecksums(root string, files []string) map[int]string {
	re := regexp.MustCompile(`^migrations/platform/(\d{4})_[a-z0-9_]+\.up\.sql$`)
	out := map[int]string{}
	for _, rel := range files {
		m := re.FindStringSubmatch(rel)
		if m == nil {
			continue
		}
		var v int
		fmt.Sscanf(m[1], "%d", &v)
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		sum := sha256.Sum256(b)
		out[v] = hex.EncodeToString(sum[:])
	}
	return out
}

func writeLegacyChecksums(root string, legacy map[int]string) error {
	versions := make([]int, 0, len(legacy))
	for v := range legacy {
		versions = append(versions, v)
	}
	sort.Ints(versions)
	var b strings.Builder
	b.WriteString("package store\n\n")
	b.WriteString("// legacyMigrationChecksums 是最近一次 `make brand-apply` 之前的平台库迁移文件 SHA-256（由 tools/brandapply 生成）。\n")
	b.WriteString("// 旧品牌创建的数据库在 platform.schema_migration 中记录旧校验和；改名后这些迁移文本把角色前缀等标识替换为新值，\n")
	b.WriteString("// 校验和随之变化。compareSchemaVersion/pending 接受旧校验和，zeokeel upgrade 成功后回写为新校验和\n")
	b.WriteString("// （normalizeLegacyChecksums）；未知校验和仍报 ErrSchemaChecksum。新库只写新校验和。\n")
	b.WriteString("var legacyMigrationChecksums = map[int]string{\n")
	for _, v := range versions {
		fmt.Fprintf(&b, "\t%d: %q,\n", v, legacy[v])
	}
	b.WriteString("}\n")
	p := filepath.Join(root, "internal/store/migrate_legacy.go")
	if _, err := os.Stat(filepath.Dir(p)); err != nil {
		return nil // 非完整仓库（测试夹具）时跳过
	}
	return os.WriteFile(p, []byte(b.String()), 0o644)
}

func runCmd(dir, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

func reverseDNS(g string) string {
	parts := strings.Split(g, ".")
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return strings.Join(parts, ".")
}
