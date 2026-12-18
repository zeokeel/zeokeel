package deploy

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// ADR-458：OfficeCLI 官方二进制 + LibreOffice headless（PDF 导出）+ 常用库与字体。
// 真实构建需要 root + 网络；这里校验来源锁定、包清单、构建期校验项，并实际运行两个包装脚本（用假的下层程序）。

var officeExtraAptPackages = []string{
	"libicu76", // OfficeCLI（.NET 自包含）需要 ICU
	"libreoffice-writer-nogui", "libreoffice-calc-nogui", "libreoffice-impress-nogui",
	"python3-requests", "python3-bs4", "python3-yaml", "python3-jinja2", "python3-charset-normalizer", "python3-xlrd",
	"python3-cryptography", // pdfminer.six 的依赖
	"tesseract-ocr", "tesseract-ocr-chi-sim",
	"fonts-liberation", "fonts-crosextra-carlito", "fonts-crosextra-caladea", "fonts-noto-color-emoji",
	"7zip", "qpdf",
}

func TestRootfsOfficeCLIAndPDF(t *testing.T) {
	lock, err := os.ReadFile("rootfs/sources.lock")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"OFFICECLI_VERSION=1.0.165",
		"OFFICECLI_DIST_URL=https://github.com/iOfficeAI/OfficeCLI/releases/download",
		"OFFICECLI_SHA256_amd64=cd86f8811322388cbc3790f720aa712271182b467b94b21cc4e32b7d124e9396",
		"OFFICECLI_SHA256_arm64=c70f153ade9e0a141b5054f6aa9b98b26d2066de121c35da9541cf25f5d30c48",
	} {
		if !strings.Contains(string(lock), want) {
			t.Errorf("sources.lock 缺少 %q", want)
		}
	}
	script, err := os.ReadFile("rootfs/build-rootfs.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(script)
	have := map[string]bool{}
	for _, p := range scriptDefaultPackages(t, s) {
		have[p] = true
	}
	for _, p := range officeExtraAptPackages {
		if !have[p] {
			t.Errorf("DEFAULT_PACKAGES 缺少 %s（ADR-458）", p)
		}
	}
	for _, p := range []string{"build-essential", "ffmpeg", "imagemagick", "python3-pdfminer", "fonts-liberation2"} {
		if have[p] {
			t.Errorf("DEFAULT_PACKAGES 不应包含 %s（ADR-458）", p)
		}
	}
	for _, want := range []string{
		"/usr/local/lib/officecli/officecli", "rootfs/bin/officecli", "rootfs/bin/office2pdf",
		"officecli --version", "officecli create", "office2pdf", "pdftoppm -png",
		"tesseract --list-langs", "chi_sim",
		"import requests, bs4, yaml, jinja2, xlrd, pdfplumber",
		"7z i", "qpdf --version",
		"SimSun", "Microsoft YaHei", "FangSong", "KaiTi", "Calibri", "Cambria",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("build-rootfs.sh 缺少 %q（ADR-458 构建期校验）", want)
		}
	}
	req, err := os.ReadFile("rootfs/pip-requirements.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, re := range []string{
		`(?m)^pdfplumber==0\.11\.9 --hash=sha256:[0-9a-f]{64}$`,
		`(?m)^pdfminer\.six==20251230 --hash=sha256:[0-9a-f]{64}$`,
		`(?m)^pypdfium2==4\.30\.1( --hash=sha256:[0-9a-f]{64}){2}$`, // amd64 与 arm64 两个 wheel
	} {
		if !regexp.MustCompile(re).Match(req) {
			t.Errorf("pip-requirements.txt 应匹配 %s", re)
		}
	}
}

func fakeExe(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestRootfsOfficeCLIWrapper：固定跳过自动更新与技能刷新；不带参数显示帮助；拒绝安装 / 注册 / 升级类子命令。
func TestRootfsOfficeCLIWrapper(t *testing.T) {
	requireBashLinux(t)
	dir := t.TempDir()
	real := fakeExe(t, dir, "real", `echo "args=$*"; echo "skip=$OFFICECLI_SKIP_UPDATE resident=$OFFICECLI_NO_AUTO_RESIDENT install=$OFFICECLI_NO_AUTO_INSTALL flush=$OFFICECLI_RESIDENT_FLUSH diag=$DOTNET_EnableDiagnostics"`)
	run := func(args ...string) (string, int) {
		cmd := exec.Command("rootfs/bin/officecli", args...)
		cmd.Env = append(os.Environ(), "ZEOKEEL_OFFICECLI_REAL="+real)
		out, err := cmd.CombinedOutput()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return string(out), code
	}
	out, code := run()
	if code != 0 || !strings.Contains(out, "args=--help") || !strings.Contains(out, "skip=1 resident=1 install=1 flush=each diag=0") {
		t.Fatalf("不带参数应显示帮助并固定环境：%d %q", code, out)
	}
	out, code = run("get", "a.docx", "/body/p[1]")
	if code != 0 || !strings.Contains(out, "args=get a.docx /body/p[1]") {
		t.Fatalf("普通命令应原样转发：%d %q", code, out)
	}
	for _, sub := range [][]string{{"install"}, {"skills", "install"}, {"mcp", "register"}, {"plugins", "install", "x"}} {
		out, code = run(sub...)
		if code != 2 || strings.Contains(out, "args=") || !strings.Contains(out, "不支持") && !strings.Contains(out, "不能") {
			t.Errorf("%v 应被拒绝（退出码 2，不调用真实程序）：%d %q", sub, code, out)
		}
	}
	if out, code = run("plugins", "list"); code != 0 || !strings.Contains(out, "args=plugins list") {
		t.Errorf("plugins list 应允许：%d %q", code, out)
	}
}

// TestRootfsOffice2PDF：每次转换独立的 LibreOffice 配置目录并在结束后删除；成功打印 PDF 路径；失败给出说明。
func TestRootfsOffice2PDF(t *testing.T) {
	requireBashLinux(t)
	bin := t.TempDir()
	work := t.TempDir()
	tmp := t.TempDir()
	// 假 soffice：记录 UserInstallation，按 --outdir 写出 <名>.pdf
	fakeExe(t, bin, "soffice", `
for a in "$@"; do case "$a" in -env:UserInstallation=file://*) echo "${a#-env:UserInstallation=file://}" >"$LOG";; esac; done
out=""; prev=""; for a in "$@"; do [ "$prev" = "--outdir" ] && out="$a"; prev="$a"; last="$a"; done
n="$(basename "$last")"; [ "$FAIL" = 1 ] && { echo "broken" >&2; exit 1; }
echo pdf >"$out/${n%.*}.pdf"
`)
	in := filepath.Join(work, "报告.docx")
	if err := os.WriteFile(in, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	logf := filepath.Join(tmp, "profile.log")
	run := func(env []string, args ...string) (string, int) {
		cmd := exec.Command(filepath.Join(mustAbs(t, "rootfs/bin"), "office2pdf"), args...)
		cmd.Env = append([]string{"PATH=" + bin + ":/usr/bin:/bin", "TMPDIR=" + tmp, "LOG=" + logf}, env...)
		out, err := cmd.CombinedOutput()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return string(out), code
	}
	out, code := run(nil, in)
	if code != 0 || strings.TrimSpace(out) != filepath.Join(work, "报告.pdf") {
		t.Fatalf("转换应成功并打印 PDF 路径：%d %q", code, out)
	}
	prof, _ := os.ReadFile(logf)
	p := strings.TrimSpace(string(prof))
	if !strings.HasPrefix(p, filepath.Join(tmp, "lo-")) {
		t.Fatalf("应使用 TMPDIR 下独立的 lo-* 配置目录：%q", p)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Errorf("结束后应删除配置目录 %s: %v", p, err)
	}
	outDir := filepath.Join(work, "out")
	if out, code = run(nil, in, outDir); code != 0 || strings.TrimSpace(out) != filepath.Join(outDir, "报告.pdf") {
		t.Fatalf("指定输出目录：%d %q", code, out)
	}
	if out, code = run([]string{"FAIL=1"}, in); code != 1 || !strings.Contains(out, "转换失败") || !strings.Contains(out, "broken") {
		t.Errorf("转换失败应给出说明与 LibreOffice 输出：%d %q", code, out)
	}
	if out, code = run(nil, filepath.Join(work, "nope.docx")); code != 1 || !strings.Contains(out, "找不到文件") {
		t.Errorf("文件不存在：%d %q", code, out)
	}
	if _, code = run(nil); code != 2 {
		t.Errorf("缺参数应退出 2：%d", code)
	}
}

func mustAbs(t *testing.T, p string) string {
	t.Helper()
	a, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// ADR-459：OfficeCLI 同版本源码包里的官方技能原样放进 /usr/share/zeokeel/skills/officecli/skills/，
// 平台只加 skills.yaml 与 platform-overlay.md；源码包按 sha256 锁定。
func TestRootfsOfficeCLISkills(t *testing.T) {
	lock, err := os.ReadFile("rootfs/sources.lock")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"OFFICECLI_SRC_URL=https://github.com/iOfficeAI/OfficeCLI/archive/refs/tags/v1.0.165.tar.gz",
		"OFFICECLI_SRC_SHA256=48f2c90c02b0277fa0fb774a73fc9e58ad3218b2a4e27ecbfc51969b53bc2b89",
	} {
		if !strings.Contains(string(lock), want) {
			t.Errorf("sources.lock 缺少 %q", want)
		}
	}
	script, err := os.ReadFile("rootfs/build-rootfs.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(script)
	for _, want := range []string{
		"/usr/share/zeokeel/skills/officecli",
		"rootfs/skills/officecli/skills.yaml", "rootfs/skills/officecli/platform-overlay.md",
		"OFFICECLI_SRC_SHA256",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("build-rootfs.sh 缺少 %q", want)
		}
	}
	idx, err := os.ReadFile("rootfs/skills/officecli/skills.yaml")
	if err != nil {
		t.Fatal(err)
	}
	dirs := regexp.MustCompile(`dir:\s*([a-z0-9-]+)`).FindAllStringSubmatch(string(idx), -1)
	if len(dirs) != 9 {
		t.Fatalf("skills.yaml 应选用 9 个官方技能，实际 %d", len(dirs))
	}
	for _, d := range dirs {
		if strings.HasPrefix(d[1], "morph") {
			t.Errorf("不提供 morph 技能（依赖浏览器预览与脚本）：%s", d[1])
		}
		if !strings.Contains(s, d[1]) {
			t.Errorf("build-rootfs.sh 没有复制官方技能目录 %s", d[1])
		}
	}
}
