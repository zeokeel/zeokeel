package deploy

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/platform"
)

// 连接器包构建脚本与三个连接器定义（第 23.5.1 节，ADR-401～404）。
// 不下载、不运行任何第三方程序：用假的发布物（file:// 地址）跑完整构建，检查目录结构、校验失败与缺项失败；
// 产物再用平台的导入逻辑（platform.ImportConnectors）验证可以离线导入。

var connectorNames = []string{"dingtalk", "lark", "tencent-meeting", "wecom"}

// ---- 静态检查：定义文件 ----

func TestConnectorDefinitions(t *testing.T) {
	for _, n := range connectorNames {
		dir := filepath.Join("connectors", n)
		b, err := os.ReadFile(filepath.Join(dir, "connector.yaml"))
		if err != nil {
			t.Fatalf("%s: %v", n, err)
		}
		m, err := platform.ParseConnectorManifest(b)
		if err != nil {
			t.Fatalf("%s connector.yaml: %v", n, err)
		}
		if m.Name != n {
			t.Errorf("%s: name = %q", n, m.Name)
		}
		if len(m.Env) == 0 || len(m.Domains) == 0 || len(m.Abilities) == 0 {
			t.Errorf("%s: env / domains / abilities 必须写全", n)
		}
		cb, err := os.ReadFile(filepath.Join(dir, "commands.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		rules, err := platform.ParseConnectorCommands(cb)
		if err != nil {
			t.Fatalf("%s commands.yaml: %v", n, err)
		}
		if len(rules) < 20 {
			t.Errorf("%s: 分类表只有 %d 条", n, len(rules))
		}
		cls := func(argv ...string) platform.ConnectorVerdict { return platform.ClassifyConnectorCommand(rules, argv) }
		if v := cls("api", "GET", "/x"); v.Kind != platform.ConnectorKindOutbound || !v.Known {
			t.Errorf("%s: 通用 api 必须归为对外，得到 %+v", n, v)
		}
		if v := cls("auth", "login"); v.Kind != platform.ConnectorKindBlocked {
			t.Errorf("%s: auth 必须屏蔽（登录由平台管理）", n)
		}
		for i, r := range rules {
			if r.Kind == platform.ConnectorKindBlocked {
				if s, _ := r.Extra["reason"].(string); strings.TrimSpace(s) == "" {
					t.Errorf("%s 第 %d 条：blocked 必须写原因", n, i+1)
				}
			} else if s, _ := r.Extra["title"].(string); strings.TrimSpace(s) == "" {
				t.Errorf("%s 第 %d 条（%v）：必须写业务化的 title", n, i+1, r.Match)
			}
			// 前面已有更短的无条件前缀时，后面的规则永远不会命中（排序错误）。
			for _, prev := range rules[:i] {
				if len(prev.Match) <= len(r.Match) && slices.Equal(prev.Match, r.Match[:len(prev.Match)]) && prev.Extra["when_flags"] == nil {
					t.Errorf("%s 第 %d 条 %v 被前面的 %v 遮住，永远不会命中", n, i+1, r.Match, prev.Match)
				}
			}
		}
		g, err := os.ReadFile(filepath.Join(dir, "guide.md"))
		if err != nil {
			t.Fatal(err)
		}
		guide := string(g)
		// 对外发送闸门（ADR-405）：教助理把一批对外动作合成一次 connector_send，预演没通过的项修正后整批重交。
		for _, want := range []string{"connector_run", "connector_send", "常用场景", "合成一次", "不要逐条提交", "预演没通过"} {
			if !strings.Contains(guide, want) {
				t.Errorf("%s guide.md 缺少 %q", n, want)
			}
		}
		if strings.Contains(guide, "直接执行，不追问") || strings.Contains(guide, "不需要等待用户确认") {
			t.Errorf("%s guide.md 不能照搬厂商 SKILL 的直接发送约定", n)
		}
		if fi, err := os.Stat(filepath.Join(dir, "icon.svg")); err != nil || fi.Size() > 32<<10 {
			t.Errorf("%s: icon.svg 缺失或超过 32 KB", n)
		}
	}
}

func TestConnectorClassificationTable(t *testing.T) {
	load := func(n string) []platform.ConnectorCommandRule {
		b, err := os.ReadFile(filepath.Join("connectors", n, "commands.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		r, err := platform.ParseConnectorCommands(b)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	cases := []struct {
		conn string
		argv []string
		kind string
	}{
		// 飞书（23.3.2.1）
		{"lark", []string{"im", "+chat-list"}, "read"},
		{"lark", []string{"im", "+messages-send", "--chat-id", "oc_1", "--text", "hi"}, "outbound"},
		{"lark", []string{"im", "messages", "urgent_app"}, "outbound"},
		{"lark", []string{"mail", "+send", "--to", "a@x.com"}, "self_write"},
		{"lark", []string{"mail", "+send", "--to", "a@x.com", "--confirm-send"}, "outbound"},
		{"lark", []string{"mail", "+reply-all", "--confirm-send"}, "outbound"},
		{"lark", []string{"calendar", "+agenda"}, "read"},
		{"lark", []string{"calendar", "+rsvp"}, "self_write"},
		{"lark", []string{"calendar", "+create", "--attendee", "ou_1"}, "outbound"},
		{"lark", []string{"approval", "tasks", "approve"}, "outbound"},
		{"lark", []string{"approval", "tasks", "query"}, "read"},
		{"lark", []string{"task", "+create", "--summary", "x"}, "self_write"},
		{"lark", []string{"task", "+create", "--assignee", "ou_2"}, "outbound"},
		{"lark", []string{"base", "+record-list"}, "blocked"},
		{"lark", []string{"config", "set", "x"}, "blocked"},
		// 钉钉（23.3.2.2）：contact 管理员级命令屏蔽
		{"dingtalk", []string{"contact", "org", "apply-approve"}, "blocked"},
		{"dingtalk", []string{"contact", "org", "apply-reject"}, "blocked"},
		{"dingtalk", []string{"contact", "org", "apply-block"}, "blocked"},
		{"dingtalk", []string{"contact", "org", "apply-remove"}, "blocked"},
		{"dingtalk", []string{"contact", "org", "create"}, "blocked"},
		{"dingtalk", []string{"contact", "account", "create"}, "blocked"},
		{"dingtalk", []string{"contact", "exclusive-account", "enable"}, "blocked"},
		{"dingtalk", []string{"contact", "exclusive-account", "disable"}, "blocked"},
		{"dingtalk", []string{"contact", "user", "search"}, "read"},
		{"dingtalk", []string{"contact", "user", "invite"}, "outbound"},
		{"dingtalk", []string{"chat", "+at-me"}, "read"},
		{"dingtalk", []string{"chat", "group", "members"}, "read"},
		{"dingtalk", []string{"chat", "group", "create"}, "outbound"},
		{"dingtalk", []string{"chat", "+dm", "--to", "张三"}, "outbound"},
		{"dingtalk", []string{"ding", "message", "send"}, "outbound"},
		{"dingtalk", []string{"todo", "task", "create", "--title", "x"}, "self_write"},
		{"dingtalk", []string{"todo", "task", "create", "--executors", "u1"}, "outbound"},
		{"dingtalk", []string{"doc", "comment", "list"}, "read"},
		{"dingtalk", []string{"doc", "comment", "create"}, "outbound"},
		{"dingtalk", []string{"report", "create"}, "outbound"},
		{"dingtalk", []string{"aitable", "chart", "share", "update"}, "blocked"},
		{"dingtalk", []string{"event", "consume"}, "blocked"},
		// 企业微信（23.3.2.3）
		{"wecom", []string{"message", "aibot", "sessions", "list"}, "read"},
		{"wecom", []string{"message", "aibot", "send", "--json", "{}"}, "outbound"},
		{"wecom", []string{"mail", "send"}, "outbound"},
		{"wecom", []string{"todo", "create", "--title", "x"}, "self_write"},
		{"wecom", []string{"todo", "create", "--assignees", "u1"}, "outbound"},
		// 参与人也可能写在 --json / --set 里（企业微信三种写法可混用），看不出来就按对外处理（D3）
		{"wecom", []string{"todo", "create", "--json", `{"title":"x","assignees":["u1"]}`}, "outbound"},
		{"wecom", []string{"todo", "update", "--set", "assignees=u1"}, "outbound"},
		{"wecom", []string{"meeting", "create"}, "outbound"},
		{"wecom", []string{"doc", "permission", "set"}, "outbound"},
		{"wecom", []string{"identity", "whoami"}, "read"},
		// 腾讯会议（ADR-498）
		{"tencent-meeting", []string{"meeting", "list"}, "read"},
		{"tencent-meeting", []string{"record", "content", "--action", "minutes"}, "read"},
		{"tencent-meeting", []string{"meeting", "list-add"}, "self_write"},
		{"tencent-meeting", []string{"meeting", "create", "--subject", "周会"}, "outbound"},
		{"tencent-meeting", []string{"meeting", "invitees-add"}, "outbound"},
		{"tencent-meeting", []string{"control", "kick"}, "outbound"},
		{"tencent-meeting", []string{"auth", "login", "--no-browser"}, "blocked"},
		{"tencent-meeting", []string{"event", "consume"}, "blocked"},
		{"tencent-meeting", []string{"update", "run"}, "blocked"},
	}
	rules := map[string][]platform.ConnectorCommandRule{}
	for _, c := range cases {
		if rules[c.conn] == nil {
			rules[c.conn] = load(c.conn)
		}
		if v := platform.ClassifyConnectorCommand(rules[c.conn], c.argv); v.Kind != c.kind {
			t.Errorf("%s %v：应为 %s，得到 %s", c.conn, c.argv, c.kind, v.Kind)
		}
	}
	// 钉钉的对内写需要 --yes 才能在非交互环境执行（平台追加）
	if v := platform.ClassifyConnectorCommand(rules["dingtalk"], []string{"todo", "task", "done"}); v.ConfirmFlag != "--yes" {
		t.Errorf("钉钉对内写应带 confirm_flag --yes，得到 %q", v.ConfirmFlag)
	}
}

// ---- 构建脚本 ----

func TestConnectorBuildScriptStatic(t *testing.T) {
	bash := requireBashLinux(t)
	p := "connectors/build-connectors.sh"
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&0o111 == 0 {
		t.Errorf("%s 应可执行", p)
	}
	if out, err := exec.Command(bash, "-n", p).CombinedOutput(); err != nil {
		t.Fatalf("语法错误: %v\n%s", err, out)
	}
	out, err := exec.Command(bash, p, "--help").CombinedOutput()
	if err != nil {
		t.Fatalf("--help 失败: %v\n%s", err, out)
	}
	for _, want := range []string{"zeokeel-connectors-", "sources.lock", "zeokeel connector import", "--arch"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("--help 缺少 %q", want)
		}
	}
	// 真实来源清单：三家都在（版本与校验值的锁定见 TestConnectorSourcesLockPinned）
	lock, err := os.ReadFile("connectors/sources.lock")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range connectorNames {
		for _, item := range []string{"version", "bin-amd64", "bin-arm64", "license"} {
			if !regexp.MustCompile(`(?m)^` + n + `\s+` + item + `\s`).Match(lock) {
				t.Errorf("sources.lock 缺少 %s %s", n, item)
			}
		}
	}
	if !regexp.MustCompile(`(?m)^dingtalk\s+notice\s`).Match(lock) {
		t.Error("钉钉（Apache-2.0）必须带 NOTICE")
	}
}

func writeTarGz(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if err := tw.WriteHeader(&tar.Header{Name: k, Mode: 0o755, Size: int64(len(files[k])), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, files[k]); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
}

func fileSHA(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// fakeRelease 准备三家的假发布物与对应的 sources.lock（file:// 地址 + 真实校验值）；drop 为要从清单里去掉的行前缀。
func fakeRelease(t *testing.T, drop ...string) (lock string, dir string) {
	t.Helper()
	dir = t.TempDir()
	cli := func(name string) string { return "#!/bin/sh\necho '{\"ok\":true,\"fake\":\"" + name + "\"}'\n" }
	writeTarGz(t, filepath.Join(dir, "lark-amd64.tar.gz"), map[string]string{"lark-cli": cli("lark"), "LICENSE": "MIT License (fake lark)\n"})
	writeTarGz(t, filepath.Join(dir, "lark-arm64.tar.gz"), map[string]string{"lark-cli": cli("lark-arm")})
	writeTarGz(t, filepath.Join(dir, "dws-amd64.tar.gz"), map[string]string{"dws-linux-amd64/dws": cli("dws")})
	writeTarGz(t, filepath.Join(dir, "dws-arm64.tar.gz"), map[string]string{"dws-linux-arm64/dws": cli("dws-arm")})
	writeTarGz(t, filepath.Join(dir, "wecom-x64.tgz"), map[string]string{"package/bin/wecom-cli": cli("wecom"), "package/package.json": "{}"})
	writeTarGz(t, filepath.Join(dir, "wecom-arm64.tgz"), map[string]string{"package/bin/wecom-cli": cli("wecom-arm")})
	// 官方技能归档（假）：skills.yaml 选用的目录 + 一个没选用的目录 + 引用文件（ADR-419）
	writeTarGz(t, filepath.Join(dir, "lark-src.tar.gz"), fakeOfficialSkills(t, "lark", "cli-1.0.9/skills"))
	writeTarGz(t, filepath.Join(dir, "dws-src.tar.gz"), fakeOfficialSkills(t, "dingtalk", "dws-2.3.4/skills/multi"))
	writeTarGz(t, filepath.Join(dir, "wecom-src.tar.gz"), fakeOfficialSkills(t, "wecom", "wecom-cli-abc/skills"))
	writeTarGz(t, filepath.Join(dir, "tmeet.tgz"), map[string]string{"package/dist/tmeet-Linux-x86_64": cli("tmeet"), "package/dist/tmeet-Linux-ARM64": cli("tmeet-arm"), "package/LICENSE": "MIT (fake tmeet)\n"})
	writeTarGz(t, filepath.Join(dir, "tmeet-src.tar.gz"), fakeOfficialSkills(t, "tencent-meeting", "tencentmeeting-cli-0.9.0/skills"))
	for name, body := range map[string]string{"dws-LICENSE": "Apache License 2.0 (fake)\n", "dws-NOTICE": "NOTICE (fake)\n", "wecom-LICENSE": "MIT (fake wecom)\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	u := func(f string) string {
		return "file://" + filepath.Join(dir, f) + " " + fileSHA(t, filepath.Join(dir, f))
	}
	lines := []string{
		"# 测试用来源清单",
		"lark version 1.0.9",
		"lark bin-amd64 " + u("lark-amd64.tar.gz") + " lark-cli",
		"lark bin-arm64 " + u("lark-arm64.tar.gz") + " lark-cli",
		"lark license " + u("lark-amd64.tar.gz") + " LICENSE",
		"lark skills " + u("lark-src.tar.gz") + " cli-1.0.9/skills",
		"dingtalk version 2.3.4",
		"dingtalk bin-amd64 " + u("dws-amd64.tar.gz") + " dws-linux-amd64/dws",
		"dingtalk bin-arm64 " + u("dws-arm64.tar.gz") + " dws-linux-arm64/dws",
		"dingtalk license " + u("dws-LICENSE"),
		"dingtalk notice " + u("dws-NOTICE"),
		"dingtalk skills " + u("dws-src.tar.gz") + " dws-2.3.4/skills/multi",
		"wecom version 0.5.0",
		"wecom bin-amd64 " + u("wecom-x64.tgz") + " package/bin/wecom-cli",
		"wecom bin-arm64 " + u("wecom-arm64.tgz") + " package/bin/wecom-cli",
		"wecom license " + u("wecom-LICENSE"),
		"wecom skills " + u("wecom-src.tar.gz") + " wecom-cli-abc/skills",
		"tencent-meeting version 0.9.0",
		"tencent-meeting bin-amd64 " + u("tmeet.tgz") + " package/dist/tmeet-Linux-x86_64",
		"tencent-meeting bin-arm64 " + u("tmeet.tgz") + " package/dist/tmeet-Linux-ARM64",
		"tencent-meeting license " + u("tmeet.tgz") + " package/LICENSE",
		"tencent-meeting skills " + u("tmeet-src.tar.gz") + " tencentmeeting-cli-0.9.0/skills",
	}
	var kept []string
	for _, l := range lines {
		skip := false
		for _, d := range drop {
			if strings.HasPrefix(l, d) {
				skip = true
			}
		}
		if !skip {
			kept = append(kept, l)
		}
	}
	lock = filepath.Join(dir, "sources.lock")
	if err := os.WriteFile(lock, []byte(strings.Join(kept, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return lock, dir
}

func runConnectorBuild(t *testing.T, bash, lock string, extra ...string) (string, string, error) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "zeokeel-connectors-20261216.tar")
	args := append([]string{"connectors/build-connectors.sh", "--sources", lock, "--out", out, "--cache-dir", t.TempDir()}, extra...)
	cmd := exec.Command(bash, args...)
	cmd.Env = append(os.Environ(), "SOURCE_DATE_EPOCH=1765843200")
	b, err := cmd.CombinedOutput()
	return out, string(b), err
}

func TestConnectorBuildWithFakeReleases(t *testing.T) {
	bash := requireBashLinux(t)
	lock, _ := fakeRelease(t)
	out, log, err := runConnectorBuild(t, bash, lock)
	if err != nil {
		t.Fatalf("构建失败: %v\n%s", err, log)
	}
	// 目录结构（23.5.1）
	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got := map[string]*tar.Header{}
	tr := tar.NewReader(f)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got[strings.TrimPrefix(h.Name, "./")] = h
	}
	for _, want := range []string{
		"lark/connector.yaml", "lark/commands.yaml", "lark/guide.md", "lark/icon.svg", "lark/LICENSE",
		"lark/bin/linux-amd64/lark-cli", "lark/bin/linux-arm64/lark-cli",
		"dingtalk/bin/linux-amd64/dws", "dingtalk/bin/linux-arm64/dws", "dingtalk/LICENSE", "dingtalk/NOTICE",
		"wecom/bin/linux-amd64/wecom-cli", "wecom/bin/linux-arm64/wecom-cli", "wecom/LICENSE",
		"tencent-meeting/bin/linux-amd64/tmeet", "tencent-meeting/bin/linux-arm64/tmeet", "tencent-meeting/LICENSE",
		"tencent-meeting/skills/tmeet-skill/SKILL.md",
	} {
		h, ok := got[want]
		if !ok {
			t.Errorf("产物缺少 %s", want)
			continue
		}
		if strings.Contains(want, "/bin/") && h.Mode&0o111 == 0 {
			t.Errorf("%s 应可执行", want)
		}
		if h.Uid != 0 || h.Gid != 0 {
			t.Errorf("%s 属主应为 0:0", want)
		}
	}
	if _, err := os.Stat(out + ".sha256"); err != nil {
		t.Error("缺少 .sha256 旁写文件")
	}
	// 版本号来自 sources.lock，平台可以离线导入
	res, err := platform.ImportConnectors(context.Background(), platform.ConnectorImportOptions{Dir: filepath.Join(t.TempDir(), "c"), TarPath: out})
	if err != nil {
		t.Fatalf("产物不能导入: %v", err)
	}
	vers := map[string]string{}
	for _, it := range res.Items {
		vers[it.Name] = it.Version
	}
	if fmt.Sprint(vers) != fmt.Sprint(map[string]string{"dingtalk": "2.3.4", "lark": "1.0.9", "tencent-meeting": "0.9.0", "wecom": "0.5.0"}) {
		t.Errorf("版本 = %v", vers)
	}
	// 可复现：同样的输入再构建一次，产物完全相同
	out2, log2, err := runConnectorBuild(t, bash, lock)
	if err != nil {
		t.Fatalf("第二次构建失败: %v\n%s", err, log2)
	}
	if fileSHA(t, out) != fileSHA(t, out2) {
		t.Error("同样的输入两次构建结果不同")
	}
}

func TestConnectorBuildOnlyAmd64(t *testing.T) {
	bash := requireBashLinux(t)
	lock, _ := fakeRelease(t, "lark bin-arm64", "dingtalk bin-arm64", "wecom bin-arm64", "tencent-meeting bin-arm64")
	if _, log, err := runConnectorBuild(t, bash, lock, "--arch", "amd64"); err != nil {
		t.Fatalf("只构建 amd64 应成功: %v\n%s", err, log)
	}
	if _, log, err := runConnectorBuild(t, bash, lock); err == nil {
		t.Fatalf("默认两种架构，缺 arm64 应失败\n%s", log)
	} else if !strings.Contains(log, "bin-arm64") {
		t.Errorf("失败原因应指出缺少的项：\n%s", log)
	}
}

func TestConnectorBuildFailures(t *testing.T) {
	bash := requireBashLinux(t)
	cases := []struct {
		name string
		edit func(t *testing.T, lock, dir string)
		want string
	}{
		{"校验值不符", func(t *testing.T, lock, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "dws-NOTICE"), []byte("被篡改\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "校验"},
		{"缺少许可证", func(t *testing.T, lock, _ string) { dropLine(t, lock, "wecom license") }, "wecom license"},
		{"Apache 许可证缺 NOTICE", func(t *testing.T, lock, _ string) { dropLine(t, lock, "dingtalk notice") }, "dingtalk notice"},
		{"缺少版本号", func(t *testing.T, lock, _ string) { dropLine(t, lock, "lark version") }, "lark version"},
		{"校验值还是占位", func(t *testing.T, lock, _ string) {
			b, _ := os.ReadFile(lock)
			s := regexp.MustCompile(`(?m)^(lark bin-amd64 \S+) [0-9a-f]{64}`).ReplaceAllString(string(b), "$1 PLACEHOLDER_SHA256")
			_ = os.WriteFile(lock, []byte(s), 0o644)
		}, "占位"},
		{"归档里没有程序", func(t *testing.T, lock, _ string) {
			b, _ := os.ReadFile(lock)
			_ = os.WriteFile(lock, []byte(strings.Replace(string(b), " package/bin/wecom-cli\n", " package/bin/nope\n", 1)), 0o644)
		}, "package/bin/nope"},
		{"清单里有未定义的连接器", func(t *testing.T, lock, _ string) {
			f, _ := os.OpenFile(lock, os.O_APPEND|os.O_WRONLY, 0)
			_, _ = f.WriteString("slack version 1.0\n")
			_ = f.Close()
		}, "slack"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			lock, dir := fakeRelease(t)
			c.edit(t, lock, dir)
			out, log, err := runConnectorBuild(t, bash, lock)
			if err == nil {
				t.Fatalf("应失败\n%s", log)
			}
			if !strings.Contains(log, c.want) {
				t.Errorf("失败原因应包含 %q：\n%s", c.want, log)
			}
			if _, err := os.Stat(out); err == nil {
				t.Error("失败时不应留下产物")
			}
		})
	}
}

func dropLine(t *testing.T, lock, prefix string) {
	t.Helper()
	b, err := os.ReadFile(lock)
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, l := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(l, prefix) {
			kept = append(kept, l)
		}
	}
	if err := os.WriteFile(lock, []byte(strings.Join(kept, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
}
