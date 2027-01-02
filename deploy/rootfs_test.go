package deploy

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// rootfs 构建脚本校验（ADR-225）：默认 bootstrap 方法（官方 Debian rootfs + chroot apt + Node 官方二进制），
// 不使用 docker；来源与 sha256 锁定在 sources.lock。真实构建需要 root + 网络，测试不运行完整构建，
// 只校验语法 / 帮助 / 来源清单 / 包列表，并在临时目录里实际运行权限归一（--normalize）与可复现打包（--pack）。

func requireBashLinux(t *testing.T) string {
	t.Helper()
	if testing.Short() || runtime.GOOS != "linux" {
		t.Skip("rootfs 构建脚本校验仅在 Linux 非 -short 下运行")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("无 bash，跳过脚本校验")
	}
	return bash
}

func TestRootfsBuildScripts(t *testing.T) {
	bash := requireBashLinux(t)
	for _, p := range []string{"rootfs/build-rootfs.sh", "rootfs/build-call-client.sh"} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatalf("缺少 %s: %v", p, err)
		}
		if fi.Mode()&0o111 == 0 {
			t.Errorf("%s 应可执行（0755）", p)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(data), "#!/usr/bin/env bash") {
			t.Errorf("%s 应使用 bash shebang", p)
		}
		if out, err := exec.Command(bash, "-n", p).CombinedOutput(); err != nil {
			t.Errorf("%s 语法错误: %v\n%s", p, err, out)
		}
	}
	// --help 不触发构建/网络/root 检查，并说明产物、方法与导入方式。
	out, err := exec.Command(bash, "rootfs/build-rootfs.sh", "--help").CombinedOutput()
	if err != nil {
		t.Fatalf("build-rootfs.sh --help 失败: %v\n%s", err, out)
	}
	help := string(out)
	for _, want := range []string{
		"zeokeel-rootfs-", "zeokeel-call", "bash", "python3", "node", "--out-dir", "--out", "--cache-dir",
		"sha256", "bootstrap", "ROOTFS_EXTRA_PACKAGES", "--format", "img", "SquashFS", "zstd", "mksquashfs",
		"cmake --build build --target sandbox-image", "runtime.base_image", "不需要 docker",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("build-rootfs.sh --help 缺少 %q:\n%s", want, help)
		}
	}
	// docker 方法已删除：显式要求时给出原因；非法方法失败。
	if out, err := exec.Command(bash, "rootfs/build-rootfs.sh", "--method", "docker").CombinedOutput(); err == nil || !strings.Contains(string(out), "ADR-225") {
		t.Errorf("--method docker 应失败并说明已移除（ADR-225）；err=%v 输出：%s", err, out)
	}
	if out, err := exec.Command(bash, "rootfs/build-rootfs.sh", "--method", "bogus").CombinedOutput(); err == nil {
		t.Errorf("非法 --method 应失败；输出：%s", out)
	}

	script, err := os.ReadFile("rootfs/build-rootfs.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(script)
	for _, bad := range []string{"docker build ", "docker export", "docker create", "debootstrap --", "mkfs.ext4"} {
		if strings.Contains(s, bad) {
			t.Errorf("build-rootfs.sh 不应再依赖 %q（运行时自研不依赖 docker，ADR-225）", bad)
		}
	}
	for _, want := range []string{
		"build-call-client.sh", "sources.lock", "SHASUMS256.txt", "sha256sum", "chroot", "umount",
		"mount -t proc", "apt-get install -y --no-install-recommends", "apt-get clean", "/var/lib/apt/lists",
		"/usr/local/bin/zeokeel-call", "/etc/zeokeel-rootfs-release", "--sort=name", "--numeric-owner", "--mtime",
		"ROOTFS_EXTRA_PACKAGES", "mksquashfs", "-comp zstd", "-mkfs-time", "-all-time", "--pack-img", "pack_rootfs_img",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("build-rootfs.sh 缺少必需内容 %q", want)
		}
	}
	// 默认包列表覆盖常用工具（20.9.1）。
	for _, pkg := range []string{
		"bash", "python3", "python3-pip", "python3-venv", "ca-certificates", "curl", "wget", "git", "openssh-client",
		"procps", "less", "unzip", "zip", "xz-utils", "bzip2", "file", "jq", "sqlite3", "tzdata", "libatomic1",
	} {
		if !regexp.MustCompile(`(?m)^\s+` + regexp.QuoteMeta(pkg) + `\s*(\\)?$`).MatchString(s) {
			t.Errorf("默认包列表缺少 %s（每行一个包）", pkg)
		}
	}
}

// TestRootfsSourcesLock 校验来源锁定清单：只允许官方来源，sha256 为 64 位小写十六进制。
func TestRootfsSourcesLock(t *testing.T) {
	data, err := os.ReadFile("rootfs/sources.lock")
	if err != nil {
		t.Fatalf("缺少 rootfs/sources.lock: %v", err)
	}
	kv := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			t.Fatalf("非法行: %q", line)
		}
		kv[k] = v
	}
	hex64 := regexp.MustCompile(`^[0-9a-f]{64}$`)
	for _, arch := range []string{"amd64", "arm64"} {
		u := kv["DEBIAN_ROOTFS_URL_"+arch]
		if !strings.HasPrefix(u, "https://raw.githubusercontent.com/debuerreotype/docker-debian-artifacts/") || !strings.Contains(u, "/trixie/slim/") {
			t.Errorf("DEBIAN_ROOTFS_URL_%s 应为 debuerreotype 官方 trixie slim：%q", arch, u)
		}
		for _, k := range []string{"DEBIAN_ROOTFS_SHA256_" + arch, "NODE_SHA256_" + arch} {
			if !hex64.MatchString(kv[k]) {
				t.Errorf("%s 应为 64 位 sha256：%q", k, kv[k])
			}
		}
	}
	if kv["NODE_VERSION"] != "26.15.0" || kv["NODE_DIST_URL"] != "https://nodejs.org/dist" {
		t.Errorf("Node 应锁定官方 26.15.0：%q %q", kv["NODE_VERSION"], kv["NODE_DIST_URL"])
	}
}

// TestRootfsNormalizeAndPack 在临时目录实际运行权限归一与打包：属主 root、去 setuid/组写/他人写、他人可读可执行、
// 删除设备与 FIFO；同一目录打包两次 sha256 相同（可复现）。
func TestRootfsNormalizeAndPack(t *testing.T) {
	bash := requireBashLinux(t)
	if os.Geteuid() != 0 {
		t.Skip("归一属主需要 root")
	}
	dir := t.TempDir()
	root := filepath.Join(dir, "root")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(root, "usr/bin"), 0o700))
	must(os.MkdirAll(filepath.Join(root, "etc"), 0o775))
	must(os.WriteFile(filepath.Join(root, "usr/bin/tool"), []byte("#!/bin/sh\n"), 0o700))
	must(os.Chmod(filepath.Join(root, "usr/bin/tool"), 0o4770))
	must(os.WriteFile(filepath.Join(root, "etc/conf"), []byte("x"), 0o660))
	must(os.Chown(filepath.Join(root, "etc/conf"), 1234, 42))
	must(os.Symlink("usr/bin", filepath.Join(root, "bin")))
	must(exec.Command("mkfifo", filepath.Join(root, "etc/fifo")).Run())

	if out, err := exec.Command(bash, "rootfs/build-rootfs.sh", "--normalize", root).CombinedOutput(); err != nil {
		t.Fatalf("--normalize 失败: %v\n%s", err, out)
	}
	check := func(rel string, want os.FileMode) {
		t.Helper()
		fi, err := os.Lstat(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		got := fi.Mode() & (os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky)
		if got != want {
			t.Errorf("%s 权限 = %v，期望 %v", rel, got, want)
		}
	}
	check("usr/bin", 0o755)
	check("etc", 0o755)
	check("usr/bin/tool", 0o755)
	check("etc/conf", 0o644)
	if _, err := os.Lstat(filepath.Join(root, "etc/fifo")); !os.IsNotExist(err) {
		t.Errorf("FIFO 应被删除: %v", err)
	}
	if out, err := exec.Command("stat", "-c", "%u:%g", filepath.Join(root, "etc/conf")).Output(); err != nil || strings.TrimSpace(string(out)) != "0:0" {
		t.Errorf("属主应归一为 0:0：%q %v", out, err)
	}

	sum := func(p string) string {
		f, err := os.Open(p)
		must(err)
		defer f.Close()
		h := sha256.New()
		_, err = io.Copy(h, f)
		must(err)
		return hex.EncodeToString(h.Sum(nil))
	}
	a, b := filepath.Join(dir, "a.tar"), filepath.Join(dir, "b.tar")
	for _, out := range []string{a, b} {
		cmd := exec.Command(bash, "rootfs/build-rootfs.sh", "--pack", root, out)
		cmd.Env = append(os.Environ(), "SOURCE_DATE_EPOCH=1795392000")
		if o, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("--pack 失败: %v\n%s", err, o)
		}
		// 两次打包之间改动 atime/ctime 不影响结果。
		must(os.Chtimes(filepath.Join(root, "etc/conf"), time.Now(), time.Now()))
	}
	if sum(a) != sum(b) {
		t.Errorf("同一目录两次打包 sha256 不同（不可复现）")
	}
	listing, err := exec.Command("tar", "-tvf", a).Output()
	must(err)
	if !strings.Contains(string(listing), "root/root") && !strings.Contains(string(listing), "0/0") {
		t.Errorf("tar 内属主应为 0/0：\n%s", listing)
	}
}

// TestRootfsPackImage 校验 SquashFS + zstd 单层只读镜像打包：输出带 SquashFS 魔数、zstd 压缩、
// 同一目录重复打包（即使源 mtime 变化）sha256 相同（可复现），由 --pack-img 直接验证打包逻辑。
func TestRootfsPackImage(t *testing.T) {
	bash := requireBashLinux(t)
	if _, err := exec.LookPath("mksquashfs"); err != nil {
		t.Skip("缺少 mksquashfs（squashfs-tools），跳过 SquashFS 镜像打包校验")
	}
	dir := t.TempDir()
	root := filepath.Join(dir, "root")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(root, "usr/bin"), 0o755))
	must(os.MkdirAll(filepath.Join(root, "etc"), 0o755))
	must(os.WriteFile(filepath.Join(root, "usr/bin/tool"), []byte("#!/bin/sh\n"), 0o755))
	must(os.WriteFile(filepath.Join(root, "etc/conf"), []byte("x"), 0o644))
	must(os.Symlink("usr/bin", filepath.Join(root, "bin")))

	sum := func(p string) string {
		f, err := os.Open(p)
		must(err)
		defer f.Close()
		h := sha256.New()
		_, err = io.Copy(h, f)
		must(err)
		return hex.EncodeToString(h.Sum(nil))
	}
	a, b := filepath.Join(dir, "a.img"), filepath.Join(dir, "b.img")
	for _, out := range []string{a, b} {
		cmd := exec.Command(bash, "rootfs/build-rootfs.sh", "--pack-img", root, out)
		cmd.Env = append(os.Environ(), "SOURCE_DATE_EPOCH=1795392000")
		if o, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("--pack-img 失败: %v\n%s", err, o)
		}
		// 两次打包之间改动 mtime 不应影响结果（-mkfs-time/-all-time 固定时间戳）。
		must(os.Chtimes(filepath.Join(root, "etc/conf"), time.Now(), time.Now()))
	}
	head := make([]byte, 4)
	f, err := os.Open(a)
	must(err)
	_, err = io.ReadFull(f, head)
	_ = f.Close()
	must(err)
	if string(head) != "hsqs" {
		t.Errorf("sandbox 镜像头应为 SquashFS 魔数 hsqs，实际 %q", head)
	}
	if sum(a) != sum(b) {
		t.Errorf("同一目录两次 SquashFS 打包 sha256 不同（不可复现）")
	}
	if unsquashfs, err := exec.LookPath("unsquashfs"); err == nil {
		out, err := exec.Command(unsquashfs, "-s", a).CombinedOutput()
		must(err)
		if !strings.Contains(string(out), "Compression zstd") {
			t.Errorf("sandbox 镜像应使用 zstd 压缩：\n%s", out)
		}
		listing, err := exec.Command(unsquashfs, "-ll", a).CombinedOutput()
		must(err)
		for _, want := range []string{"usr/bin/tool", "etc/conf", "bin"} {
			if !strings.Contains(string(listing), want) {
				t.Errorf("SquashFS 镜像缺少 %q：\n%s", want, listing)
			}
		}
	}
}

// TestSandboxImageCMakeTarget：沙箱基础镜像统一由 CMake 目标 sandbox-image 构建（调用 build-rootfs.sh --format img，
// 产物为 SquashFS + zstd 单层只读镜像）；发布流水线与本地镜像构建说明都使用该目标，不直接调用脚本。
func TestSandboxImageCMakeTarget(t *testing.T) {
	dist, err := os.ReadFile("../cmake/Dist.cmake")
	if err != nil {
		t.Fatal(err)
	}
	d := string(dist)
	for _, want := range []string{
		"add_custom_target(sandbox-image", "ZEOKEEL_SANDBOX_IMAGE", "deploy/rootfs/build-rootfs.sh",
		"--format img", "--target sandbox-image", "SquashFS",
	} {
		if !strings.Contains(d, want) {
			t.Errorf("cmake/Dist.cmake 缺少 %q（沙箱镜像必须通过 CMake 目标构建）", want)
		}
	}
	rel, err := os.ReadFile("../.github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	rs := string(rel)
	for _, want := range []string{"--target sandbox-image", "squashfs-tools"} {
		if !strings.Contains(rs, want) {
			t.Errorf("release.yml 缺少 %q（sandbox.img 通过 CMake 目标构建，构建机安装 squashfs-tools）", want)
		}
	}
	if strings.Contains(rs, "deploy/rootfs/build-rootfs.sh") {
		t.Error("release.yml 不应直接调用 deploy/rootfs/build-rootfs.sh，应通过 CMake 目标 sandbox-image")
	}
	tg, err := os.ReadFile("../.github/workflows/test-go.yml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tg), "--target sandbox-rootfs-tar") {
		t.Error("test-go.yml 的测试 rootfs 也应通过 CMake 目标 sandbox-rootfs-tar 构建")
	}
	if strings.Contains(string(tg), "deploy/rootfs/build-rootfs.sh") {
		t.Error("test-go.yml 不应直接调用 deploy/rootfs/build-rootfs.sh，应通过 CMake 目标构建")
	}
	df, err := os.ReadFile("Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(df), "--target sandbox-image") {
		t.Error("Dockerfile 构建说明应使用 cmake --build build --target sandbox-image")
	}
}

func TestRootfsReadme(t *testing.T) {
	data, err := os.ReadFile("rootfs/README.md")
	if err != nil {
		t.Fatal(err)
	}
	r := string(data)
	for _, want := range []string{
		"build-rootfs.sh", "sources.lock", "zeokeel-call", "zeokeel-rootfs-", "sandbox.img", "mksquashfs",
		"SquashFS", "zstd", "cmake --build build --target sandbox-image", "sha256", "loop", "不需要 Docker",
	} {
		if !strings.Contains(r, want) {
			t.Errorf("rootfs/README.md 缺少 %q", want)
		}
	}
}

// officeAptPackages 是规格 21.9.3 承诺预装的办公/文档类系统包（B1，ADR-363）：
// 生成 Word/Excel/PPT/图表、PDF 取文本、文档格式转换、全文搜索、中文字体。
var officeAptPackages = []string{
	"python3-pandas", "python3-openpyxl", "python3-docx", "python3-matplotlib", "python3-pypdf",
	"python3-xlsxwriter", "python3-pil", "python3-lxml", "python3-typing-extensions",
	"pandoc", "poppler-utils", "ripgrep", "fonts-noto-cjk",
}

// scriptDefaultPackages 从 build-rootfs.sh 中解析 DEFAULT_PACKAGES=( … ) 的包名（每行一个）。
func scriptDefaultPackages(t *testing.T, script string) []string {
	t.Helper()
	m := regexp.MustCompile(`(?s)DEFAULT_PACKAGES=\(\n(.*?)\n\)`).FindStringSubmatch(script)
	if m == nil {
		t.Fatal("build-rootfs.sh 中找不到 DEFAULT_PACKAGES=( … )")
	}
	var pkgs []string
	for _, line := range strings.Split(m[1], "\n") {
		if f := strings.TrimSpace(line); f != "" && !strings.HasPrefix(f, "#") {
			pkgs = append(pkgs, f)
		}
	}
	return pkgs
}

// TestRootfsOfficeSoftware（B1，ADR-363）：rootfs 必须预装规格 21.9.3 承诺的办公软件，构建时实际校验可用，
// apt 没有的 Python 包（python-pptx）在构建时按锁定哈希用 pip 安装；规格 20.9.1 的包清单与脚本一致。
func TestRootfsOfficeSoftware(t *testing.T) {
	script, err := os.ReadFile("rootfs/build-rootfs.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(script)
	pkgs := scriptDefaultPackages(t, s)
	have := map[string]bool{}
	for _, p := range pkgs {
		have[p] = true
	}
	for _, p := range officeAptPackages {
		if !have[p] {
			t.Errorf("DEFAULT_PACKAGES 缺少办公软件 %s（规格 21.9.3）", p)
		}
	}
	// 构建时实际校验：缺任何一项不产出半成品（否则员工"生成 Word"必然失败，B1）。
	for _, want := range []string{
		"import docx, openpyxl, pandas, matplotlib, pptx, pypdf, xlsxwriter",
		"pandoc --version", "pdftotext -v", "rg --version", "Noto Sans CJK",
		"/etc/matplotlibrc", // 图表默认中文字体，避免中文显示成方框
		"pip-requirements.txt", "--require-hashes", "--no-deps", "--no-cache-dir", "ROOTFS_EXTRA_PIP_PACKAGES",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("build-rootfs.sh 缺少 %q", want)
		}
	}
	req, err := os.ReadFile("rootfs/pip-requirements.txt")
	if err != nil {
		t.Fatalf("缺少 rootfs/pip-requirements.txt（apt 没有的 Python 包，按哈希锁定）: %v", err)
	}
	if !regexp.MustCompile(`(?m)^python-pptx==\d+\.\d+\.\d+ --hash=sha256:[0-9a-f]{64}$`).Match(req) {
		t.Errorf("pip-requirements.txt 应以 `python-pptx==X.Y.Z --hash=sha256:<64hex>` 锁定：\n%s", req)
	}
	// 规格一致：20.9.1 的构建说明列出脚本的全部默认包；21.9.3 的预装清单与 20.9.1 一致。
	spec20, err := os.ReadFile("../docs/spec/20-agent-platform.md")
	if err != nil {
		t.Fatal(err)
	}
	sec := string(spec20)
	if i := strings.Index(sec, "### 20.9.1"); i >= 0 {
		sec = sec[i:]
		if j := strings.Index(sec, "### 20.9.2"); j > 0 {
			sec = sec[:j]
		}
	} else {
		t.Fatal("规格 20 章缺少 20.9.1 节")
	}
	for _, p := range append(pkgs, "python-pptx") {
		if !strings.Contains(sec, p) {
			t.Errorf("规格 20.9.1 的 rootfs 包清单缺少 %s（脚本 DEFAULT_PACKAGES 与规格须一致）", p)
		}
	}
	spec21, err := os.ReadFile("../docs/spec/21-personal-agent.md")
	if err != nil {
		t.Fatal(err)
	}
	if i := strings.Index(string(spec21), "### 21.9.3 rootfs"); i < 0 || !strings.Contains(string(spec21)[i:], "python-pptx") ||
		!strings.Contains(string(spec21)[i:], "ADR-363") {
		t.Error("规格 21.9.3 应列出 python-pptx 并引用 ADR-363（与脚本一致）")
	}
}

// TestRootfsPythonAliasAndChineseFont（N4、N9，ADR-375）：
//   - 模型常先敲 `python`/`pip`：rootfs 预装 python-is-python3，构建校验 `python --version`、`pip --version`、`python -c "import docx"`；
//   - Noto CJK 在 Debian 是 TTC，matplotlib 只读第 0 个字面（JP），rc 里写 SC 也解析成 JP：
//     构建时用 fontTools 从 TTC 抽出 SC 字面放进 matplotlib 自带字体目录，并断言默认 sans-serif 解析为 SC；
//   - fontconfig 在未指定语言时 CJK 回退到 JP：/etc/fonts/local.conf 用 prefer 让中文回退优先 SC，构建断言 fc-match 结果。
func TestRootfsPythonAliasAndChineseFont(t *testing.T) {
	script, err := os.ReadFile("rootfs/build-rootfs.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(script)
	have := map[string]bool{}
	for _, p := range scriptDefaultPackages(t, s) {
		have[p] = true
	}
	if !have["python-is-python3"] {
		t.Error("DEFAULT_PACKAGES 缺少 python-is-python3（沙箱里应能直接用 python 命令，N4）")
	}
	for _, want := range []string{
		"python --version", "pip --version", `python -c "import docx"`,
		"TTCollection", "get_data_path()", // 从 TTC 抽出 SC 字面放进 matplotlib 自带字体目录
		"/etc/fonts/local.conf", "<prefer>",
		"fc-match", "charset=4e2d", // fontconfig 中文回退断言
		"Noto Sans CJK SC",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("build-rootfs.sh 缺少 %q", want)
		}
	}
	// matplotlib 解析结果必须断言为 SC，而不只是 rc 里写了 SC。
	if !regexp.MustCompile(`findfont\(.*\)[\s\S]{0,400}Noto Sans CJK SC`).MatchString(s) {
		t.Error("build-rootfs.sh 应断言 matplotlib 默认 sans-serif 实际解析为 Noto Sans CJK SC")
	}
	// matplotlibrc 里 SC 排第一。
	if m := regexp.MustCompile(`font\.sans-serif:\s*([^,\n]+)`).FindStringSubmatch(s); m == nil || strings.TrimSpace(m[1]) != "Noto Sans CJK SC" {
		t.Errorf("/etc/matplotlibrc 的 font.sans-serif 第一项应为 Noto Sans CJK SC，实际 %v", m)
	}
}

// TestRootfsMCPToolsAndMirrors（ADR-417、ADR-418）：命令型 MCP 常用 npx / uvx 启动，基础镜像必须带齐：
//   - node 官方包里的 npm/npx；Node 25 起官方包不再带 corepack，按 sources.lock 锁定的 corepack tgz（sha256）安装并 enable（pnpm/yarn）；
//   - uv/uvx 用 astral-sh 官方单文件二进制，版本与 sha256 锁定在 sources.lock，构建时再与官方 .sha256 比对；
//   - 默认国内源写进镜像全局配置：npm 内置 npmrc（不受沙箱 NPM_CONFIG_PREFIX 影响）、/etc/pip.conf、/etc/uv/uv.toml；
//     构建时的 apt 源默认国内 Debian 镜像（http，slim 镜像在装 ca-certificates 之前没有 CA 证书），均可用环境变量覆盖；
//   - 构建末尾实际校验 npx/uv/uvx/pnpm/yarn 版本与三处源配置，缺一项不产出半成品。
func TestRootfsMCPToolsAndMirrors(t *testing.T) {
	script, err := os.ReadFile("rootfs/build-rootfs.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(script)
	for _, want := range []string{
		// 工具与校验
		"npx --version", "uv --version", "uvx --version", "corepack --version", "corepack enable",
		"pnpm --version", "yarn --version", "npm --version",
		"UV_VERSION", "UV_SHA256_", "COREPACK_VERSION", "COREPACK_SHA256", ".sha256",
		"/usr/local/bin/uv", "/usr/local/bin/uvx",
		// 默认国内源与覆盖方式
		"ROOTFS_DEBIAN_MIRROR", "http://mirrors.ustc.edu.cn/debian",
		"ROOTFS_NPM_REGISTRY", "https://registry.npmmirror.com",
		"ROOTFS_PYPI_INDEX", "https://mirrors.aliyun.com/pypi/simple/",
		"lib/node_modules/npm/npmrc", "/etc/pip.conf", "/etc/uv/uv.toml", "[[index]]", "default = true",
		"npm config get registry", "pip config list", "UV_CACHE_DIR",
		// 复用 apt 下载缓存（构建机重复构建不必重新下载 Debian 包）
		"apt-archives",
		// 版本说明写入 release
		"UV_VERSION=", "COREPACK_VERSION=", "NPM_REGISTRY=", "PYPI_INDEX=",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("build-rootfs.sh 缺少 %q", want)
		}
	}
	// 平台注入的默认值与镜像内默认值必须一致（internal/platform/runtime_mirrors.go）。
	plat, err := os.ReadFile("../internal/platform/runtime_mirrors.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, lit := range []string{`"https://registry.npmmirror.com"`, `"https://mirrors.aliyun.com/pypi/simple/"`} {
		if !strings.Contains(string(plat), lit) {
			t.Errorf("平台默认软件源应与镜像一致：runtime_mirrors.go 缺少 %s", lit)
		}
	}

	// --help 说明可覆盖的源。
	bash := requireBashLinux(t)
	out, err := exec.Command(bash, "rootfs/build-rootfs.sh", "--help").CombinedOutput()
	if err != nil {
		t.Fatalf("--help 失败: %v", err)
	}
	for _, want := range []string{"ROOTFS_NPM_REGISTRY", "ROOTFS_PYPI_INDEX", "ROOTFS_DEBIAN_MIRROR", "uv", "npx", "pnpm"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("--help 缺少 %q", want)
		}
	}

	// sources.lock：uv 与 corepack 锁定版本与 sha256，只允许官方来源。
	data, err := os.ReadFile("rootfs/sources.lock")
	if err != nil {
		t.Fatal(err)
	}
	kv := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok && !strings.HasPrefix(k, "#") {
			kv[k] = v
		}
	}
	hex64 := regexp.MustCompile(`^[0-9a-f]{64}$`)
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(kv["UV_VERSION"]) {
		t.Errorf("UV_VERSION 应锁定为 X.Y.Z：%q", kv["UV_VERSION"])
	}
	if kv["UV_DIST_URL"] != "https://github.com/astral-sh/uv/releases/download" {
		t.Errorf("UV_DIST_URL 应为 astral-sh 官方 GitHub 发布：%q", kv["UV_DIST_URL"])
	}
	for _, k := range []string{"UV_SHA256_amd64", "UV_SHA256_arm64", "COREPACK_SHA256"} {
		if !hex64.MatchString(kv[k]) {
			t.Errorf("%s 应为 64 位 sha256：%q", k, kv[k])
		}
	}
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(kv["COREPACK_VERSION"]) {
		t.Errorf("COREPACK_VERSION 应锁定为 X.Y.Z：%q", kv["COREPACK_VERSION"])
	}
	if want := "https://registry.npmjs.org/corepack/-/corepack-" + kv["COREPACK_VERSION"] + ".tgz"; kv["COREPACK_URL"] != want {
		t.Errorf("COREPACK_URL 应为 npm 官方 registry 的 %s：%q", want, kv["COREPACK_URL"])
	}

	// 规格：20.9.1 写明工具与默认源；第 2 章登记 uv（名称、版本、许可证）与 corepack。
	spec20, err := os.ReadFile("../docs/spec/20-agent-platform.md")
	if err != nil {
		t.Fatal(err)
	}
	sec := string(spec20)
	if i := strings.Index(sec, "### 20.9.1"); i >= 0 {
		sec = sec[i:]
		if j := strings.Index(sec, "### 20.9.2"); j > 0 {
			sec = sec[:j]
		}
	}
	for _, want := range []string{"uv", "uvx", "npx", "corepack", "pnpm", "registry.npmmirror.com", "mirrors.aliyun.com/pypi/simple/",
		"/etc/pip.conf", "/etc/uv/uv.toml", "NPM_CONFIG_REGISTRY", "PIP_INDEX_URL", "UV_DEFAULT_INDEX", "ADR-417", "ADR-418"} {
		if !strings.Contains(sec, want) {
			t.Errorf("规格 20.9.1 缺少 %q", want)
		}
	}
	spec2, err := os.ReadFile("../docs/spec/02-tech-baseline.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"uv", kv["UV_VERSION"], "MIT OR Apache-2.0", "corepack", kv["COREPACK_VERSION"]} {
		if !strings.Contains(string(spec2), want) {
			t.Errorf("规格第 2 章应登记沙箱镜像内的 uv / corepack（名称、版本、许可证），缺少 %q", want)
		}
	}
}
