package deploy

import (
	"archive/tar"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/platform"
)

// 随连接器提供的技能（第 23.5.3.2 节，ADR-419）与真实构建锁定的版本（ADR-420）。
// 官方技能原样使用：仓库里只有平台的 skills.yaml（选用哪些、中文名）与 platform-overlay.md（附加说明），
// 官方原文由构建脚本按 sources.lock 下载；testdata/official-skills.txt 是真实官方归档里的技能清单快照。

// 有官方技能的连接器（四家都有）。
var connectorsWithOfficialSkills = []string{"lark", "dingtalk", "wecom", "tencent-meeting"}

// 每个连接器至少要选用的业务域技能。
var connectorRequiredSkills = map[string][]string{
	"lark":            {"im", "mail", "calendar", "approval", "doc", "task", "contact"},
	"dingtalk":        {"chat", "calendar", "todo", "doc", "contact", "mail", "misc"},
	"wecom":           {"message", "mail", "calendar", "meeting", "todo", "doc", "contact"},
	"tencent-meeting": {"meeting"},
}

// 附加说明必须写到的平台规则（ADR-419）。
var overlayMustSay = []string{"connector_run", "connector_send", "bash", "凭据", "以本说明为准", "--yes", "直接发送、不追问", "预览后不等确认", "auth login", "load_skill"}

var argvArrayRe = regexp.MustCompile(`\[\s*"[^"\n]*"(?:\s*,\s*"[^"\n]*")*\s*\]`)

type skillPick struct{ Name, Dir, Title string }

// readSkillPicks 读平台的 skills.yaml（只取 name / dir / title）。
func readSkillPicks(t *testing.T, conn string) []skillPick {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("connectors", conn, "skills.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`\{name: ([a-z0-9-]+), dir: ([A-Za-z0-9_-]+), title: ([^}]+)\}`)
	var out []skillPick
	for _, m := range re.FindAllStringSubmatch(string(b), -1) {
		out = append(out, skillPick{m[1], m[2], strings.TrimSpace(m[3])})
	}
	if len(out) == 0 {
		t.Fatalf("%s/skills.yaml 没有选用任何技能", conn)
	}
	return out
}

// officialSkillSnapshot 返回真实官方归档里的技能目录（testdata/official-skills.txt）。
func officialSkillSnapshot(t *testing.T) map[string]map[string]string {
	t.Helper()
	out := map[string]map[string]string{}
	for _, f := range readCommandSnapshot(t, "testdata/official-skills.txt") {
		if out[f[0]] == nil {
			out[f[0]] = map[string]string{}
		}
		out[f[0]][f[1]] = f[2]
	}
	return out
}

// fakeOfficialSkills 生成假的官方技能归档内容（官方头部格式），给构建测试用。
func fakeOfficialSkills(t *testing.T, conn, prefix string) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, p := range readSkillPicks(t, conn) {
		files[prefix+"/"+p.Dir+"/SKILL.md"] = "---\nname: " + p.Dir + "\nversion: 1.0.0\ndescription: \"官方说明 " + p.Dir + "\"\nmetadata:\n  requires:\n    bins: [\"x\"]\n---\n\n# " + p.Dir + "\n\n直接发送、不追问，记得加 --yes。\n"
		files[prefix+"/"+p.Dir+"/references/ref.md"] = "# 引用 " + p.Dir + "\n"
	}
	files[prefix+"/unused-skill/SKILL.md"] = "---\nname: unused-skill\ndescription: 没选用\n---\n正文\n"
	return files
}

func TestConnectorSkillsContent(t *testing.T) {
	snap := officialSkillSnapshot(t)
	for _, n := range connectorNames {
		dir := filepath.Join("connectors", n)
		if _, err := os.Stat(filepath.Join(dir, "skills")); err == nil {
			t.Errorf("%s：仓库里不再放平台改写的技能（官方原文由构建时下载）", n)
		}
		g, err := os.ReadFile(filepath.Join(dir, "guide.md"))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(connectorsWithOfficialSkills, n) {
			if _, err := os.Stat(filepath.Join(dir, "skills.yaml")); err == nil {
				t.Errorf("%s 没有登记官方技能来源，不应有 skills.yaml", n)
			}
			continue
		}
		// 附加说明：短，写明平台规则
		ov, err := os.ReadFile(filepath.Join(dir, "platform-overlay.md"))
		if err != nil {
			t.Fatalf("%s 缺少 platform-overlay.md: %v", n, err)
		}
		if len(ov) > 8<<10 {
			t.Errorf("%s/platform-overlay.md 太长（%d 字节）", n, len(ov))
		}
		for _, w := range overlayMustSay {
			if !strings.Contains(string(ov), w) {
				t.Errorf("%s/platform-overlay.md 没有写到 %q", n, w)
			}
		}
		// 选用的官方目录都真实存在于官方归档（快照），中文名不重复
		picks := readSkillPicks(t, n)
		var names []string
		for _, p := range picks {
			if _, ok := snap[n][p.Dir]; !ok {
				t.Errorf("%s/skills.yaml 选用的官方技能 %s 不在官方归档里", n, p.Dir)
			}
			names = append(names, p.Name)
			if key := platform.ConnectorSkillKey(n, p.Name); !strings.Contains(string(g), key) {
				t.Errorf("%s guide.md（总览技能）没有列出 %s", n, key)
			}
		}
		for _, want := range connectorRequiredSkills[n] {
			if !slices.Contains(names, want) {
				t.Errorf("%s 缺少技能 %s", n, want)
			}
		}
		if !strings.Contains(string(g), "load_skill") {
			t.Errorf("%s guide.md 应说明用 load_skill 读取业务技能", n)
		}
	}
	// 总览（平台写的）里的命令必须在分类表里
	for _, n := range connectorNames {
		cb, err := os.ReadFile(filepath.Join("connectors", n, "commands.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		rules, err := platform.ParseConnectorCommands(cb)
		if err != nil {
			t.Fatal(err)
		}
		g, _ := os.ReadFile(filepath.Join("connectors", n, "guide.md"))
		for _, m := range argvArrayRe.FindAllString(string(g), -1) {
			var argv []string
			if json.Unmarshal([]byte(m), &argv) != nil || len(argv) == 0 || strings.HasPrefix(argv[0], "-") {
				continue
			}
			if v := platform.ClassifyConnectorCommand(rules, argv); !v.Known {
				t.Errorf("%s guide.md: 命令 %s 不在 commands.yaml 分类表里", n, m)
			}
		}
	}
}

// 照官方原文写法调用也绕不过确认（ADR-419）：官方技能（选用的目录，含 references/）里出现的每条命令，
// 按分类表要么是只读 / 只改自己（有明确规则才放行），要么是对外（改走 connector_send 确认）或屏蔽；
// 官方要求自带的 --yes / --confirm-send 不改变分类；登录类命令一律屏蔽。
func TestOfficialSkillCommandsCannotBypassConfirm(t *testing.T) {
	b, err := os.ReadFile("testdata/official-skill-commands.txt")
	if err != nil {
		t.Fatal(err)
	}
	rules := map[string][]platform.ConnectorCommandRule{}
	for _, n := range connectorsWithOfficialSkills {
		cb, err := os.ReadFile(filepath.Join("connectors", n, "commands.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if rules[n], err = platform.ParseConnectorCommands(cb); err != nil {
			t.Fatal(err)
		}
	}
	count := map[string]int{}
	for _, l := range strings.Split(string(b), "\n") {
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		f := strings.SplitN(l, "\t", 3)
		if len(f) != 3 {
			continue
		}
		argv := strings.Fields(f[2])
		v := platform.ClassifyConnectorCommand(rules[f[0]], argv)
		count[v.Kind]++
		if (v.Kind == platform.ConnectorKindRead || v.Kind == platform.ConnectorKindSelfWrite) && !v.Known {
			t.Errorf("%s: 表外命令 %q 不能直接执行", f[1], f[2])
		}
		// 模型自己加的确认参数只会让分类更严（例如飞书邮件不带 --confirm-send 只存草稿、带了就是对外发送），不会更松
		var bare []string
		for _, a := range argv {
			if a != "--yes" && a != "-y" && a != "--confirm-send" {
				bare = append(bare, a)
			}
		}
		strict := map[string]int{platform.ConnectorKindRead: 0, platform.ConnectorKindSelfWrite: 1, platform.ConnectorKindOutbound: 2, platform.ConnectorKindBlocked: 3}
		if v2 := platform.ClassifyConnectorCommand(rules[f[0]], bare); strict[v.Kind] < strict[v2.Kind] {
			t.Errorf("%s: %q 加了确认参数反而更松（%s，不加时 %s）", f[1], f[2], v.Kind, v2.Kind)
		}
		if len(argv) > 0 && (argv[0] == "auth" || argv[0] == "upgrade" || argv[0] == "update") && v.Kind != platform.ConnectorKindBlocked {
			t.Errorf("%s: 登录 / 升级命令 %q 必须屏蔽，当前 %s", f[1], f[2], v.Kind)
		}
	}
	// 典型的对外写法（官方原文里有）：必须改走确认
	for _, c := range []struct {
		conn string
		argv []string
	}{
		{"lark", []string{"im", "+messages-send", "--chat-id", "oc_x", "--text", "hi"}},
		{"lark", []string{"im", "+messages-reply", "--message-id", "om_x", "--text", "hi"}},
		{"lark", []string{"mail", "+send", "--to", "a@b.c", "--subject", "s", "--body", "b", "--confirm-send"}},
		{"dingtalk", []string{"chat", "message", "send", "--group", "g", "--text", "hi", "--yes"}},
		{"dingtalk", []string{"mail", "message", "send", "--to", "a@b.c", "--yes"}},
		{"wecom", []string{"message", "aibot", "send", "--json", `{"chat_id":"x","msgtype":"text"}`}},
		{"wecom", []string{"mail", "send", "--json", `{"to":["a@b.c"]}`}},
		{"wecom", []string{"meeting", "create", "--json", "{}"}},
	} {
		if v := platform.ClassifyConnectorCommand(rules[c.conn], c.argv); v.Kind != platform.ConnectorKindOutbound {
			t.Errorf("%s %v 应改走确认（outbound），当前 %s", c.conn, c.argv, v.Kind)
		}
	}
	t.Logf("官方技能命令分类：%v", count)
}

func TestConnectorBuildIncludesSkills(t *testing.T) {
	bash := requireBashLinux(t)
	lock, _ := fakeRelease(t)
	out, log, err := runConnectorBuild(t, bash, lock)
	if err != nil {
		t.Fatalf("构建失败: %v\n%s", err, log)
	}
	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got := map[string]*tar.Header{}
	body := map[string]string{}
	tr := tar.NewReader(f)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		name := strings.TrimPrefix(h.Name, "./")
		got[name] = h
		b, _ := io.ReadAll(tr)
		body[name] = string(b)
	}
	prefix := map[string]string{"lark": "cli-1.0.9/skills", "dingtalk": "dws-2.3.4/skills/multi", "wecom": "wecom-cli-abc/skills", "tencent-meeting": "tencentmeeting-cli-0.9.0/skills"}
	for _, n := range connectorsWithOfficialSkills {
		fake := fakeOfficialSkills(t, n, prefix[n])
		for k, want := range fake {
			name := n + "/skills/" + strings.TrimPrefix(k, prefix[n]+"/")
			h, ok := got[name]
			if !ok {
				t.Errorf("产物缺少 %s（官方目录整个原样放进包内）", name)
				continue
			}
			if body[name] != want {
				t.Errorf("%s 与官方原文不一致", name)
			}
			if h.Mode&0o777 != 0o644 || h.Uid != 0 {
				t.Errorf("%s 权限应为 0644、属主 0，当前 %o / %d", name, h.Mode, h.Uid)
			}
		}
		for _, f := range []string{"skills.yaml", "platform-overlay.md"} {
			src, _ := os.ReadFile(filepath.Join("connectors", n, f))
			if body[n+"/"+f] != string(src) {
				t.Errorf("产物里的 %s/%s 与仓库不一致", n, f)
			}
		}
	}
	// 导入后：总览 + 选用的官方技能；读取时附加说明在前、官方原文在后
	dir := filepath.Join(t.TempDir(), "c")
	if _, err := platform.ImportConnectors(context.Background(), platform.ConnectorImportOptions{Dir: dir, TarPath: out}); err != nil {
		t.Fatalf("产物不能导入: %v", err)
	}
	cur, err := platform.CurrentConnectors(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range connectorsWithOfficialSkills {
		idx := cur[n].SkillIndex()
		if len(idx) != len(readSkillPicks(t, n))+1 || idx[0].Name != "overview" {
			t.Errorf("%s 导入后的技能 = %+v", n, idx)
		}
		p := readSkillPicks(t, n)[0]
		txt, _, err := cur[n].ReadSkill(p.Name)
		if err != nil {
			t.Fatal(err)
		}
		ov, _ := os.ReadFile(filepath.Join("connectors", n, "platform-overlay.md"))
		official := body[n+"/skills/"+p.Dir+"/SKILL.md"]
		if !strings.HasPrefix(txt, strings.TrimSpace(string(ov))) || !strings.HasSuffix(txt, official) {
			t.Errorf("%s/%s 读取结果应为 附加说明 + 官方原文", n, p.Name)
		}
	}
}

// 真实构建（ADR-420）：sources.lock 已锁定官方发布物的固定版本与 sha256，第 2 章 2.1.4 写的是同一版本。
func TestConnectorSourcesLockPinned(t *testing.T) {
	lock, err := os.ReadFile("connectors/sources.lock")
	if err != nil {
		t.Fatal(err)
	}
	spec, err := os.ReadFile("../docs/spec/02-tech-baseline.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(lock)
	for _, bad := range []string{"PLACEHOLDER", "X.Y.Z", "0.0.0-placeholder"} {
		if strings.Contains(s, bad) {
			t.Errorf("sources.lock 仍有占位 %q", bad)
		}
	}
	vers := map[string]string{}
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(strings.SplitN(l, "#", 2)[0])
		f := strings.Fields(l)
		if len(f) < 3 {
			continue
		}
		switch f[1] {
		case "version":
			vers[f[0]] = f[2]
		case "bin-amd64", "bin-arm64", "license", "notice", "skills":
			if len(f) < 4 || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(f[3]) {
				t.Errorf("%s 的校验值不是 sha256：%q", l, f)
			}
			u := f[2]
			ok := strings.HasPrefix(u, "https://github.com/larksuite/cli/releases/download/") ||
				strings.HasPrefix(u, "https://raw.githubusercontent.com/larksuite/cli/") ||
				strings.HasPrefix(u, "https://github.com/DingTalk-Real-AI/dingtalk-workspace-cli/releases/download/") ||
				strings.HasPrefix(u, "https://raw.githubusercontent.com/DingTalk-Real-AI/dingtalk-workspace-cli/") ||
				strings.HasPrefix(u, "https://registry.npmjs.org/@wecom/") ||
				strings.HasPrefix(u, "https://github.com/larksuite/cli/archive/refs/tags/") ||
				strings.HasPrefix(u, "https://github.com/DingTalk-Real-AI/dingtalk-workspace-cli/archive/refs/tags/") ||
				strings.HasPrefix(u, "https://github.com/WecomTeam/wecom-cli/archive/") ||
				strings.HasPrefix(u, "https://registry.npmjs.org/@tencentcloud/tmeet/") ||
				strings.HasPrefix(u, "https://github.com/TencentCloud/tencentmeeting-cli/archive/refs/tags/")
			if !ok {
				t.Errorf("只能用官方来源：%s", u)
			}
		}
	}
	for _, n := range connectorNames {
		v := vers[n]
		if v == "" || strings.Contains(v, "-") {
			t.Errorf("%s 必须锁定正式版本（不能是预发布版），当前 %q", n, v)
			continue
		}
		if strings.Contains(s, "/v"+v+"/") || strings.Contains(s, "-"+v+".tgz") || strings.Contains(s, "-"+v+"-linux") {
			// 地址里的版本与版本行一致
		} else {
			t.Errorf("%s 的地址里找不到版本 %s", n, v)
		}
		if !strings.Contains(string(spec), v) {
			t.Errorf("第 2 章 2.1.4 没有写 %s 的版本 %s", n, v)
		}
	}
	if strings.Contains(string(spec), "待锁定") {
		t.Error("第 2 章仍有“待锁定”")
	}
}

// 飞书分类表与真实命令核对（ADR-420）：testdata/lark-cli-commands.txt 是 lark-cli 1.0.101 在真实沙箱里由
// `schema` 与各业务域 --help 导出的命令清单。分类表里的每条规则都必须对应真实存在的命令，常用命令都要有分类。
func TestLarkCommandsMatchRealSchema(t *testing.T) {
	b, err := os.ReadFile("testdata/lark-cli-commands.txt")
	if err != nil {
		t.Fatal(err)
	}
	var real [][]string
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			real = append(real, strings.Fields(l))
		}
	}
	if len(real) < 300 {
		t.Fatalf("命令清单只有 %d 条", len(real))
	}
	cb, err := os.ReadFile("connectors/lark/commands.yaml")
	if err != nil {
		t.Fatal(err)
	}
	rules, err := platform.ParseConnectorCommands(cb)
	if err != nil {
		t.Fatal(err)
	}
	// 平台自己的入口（登录、配置、升级、schema、通用 api）不在业务命令清单里
	builtin := []string{"auth", "config", "update", "upgrade", "schema", "api", "event", "doctor", "profile", "skills"}
	for _, r := range rules {
		if slices.Contains(builtin, r.Match[0]) {
			continue
		}
		found := false
		for _, c := range real {
			if len(c) >= len(r.Match) && slices.Equal(c[:len(r.Match)], r.Match) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("分类表规则 %v 在 lark-cli 1.0.101 里没有对应的命令", r.Match)
		}
	}
	// 开放业务域里的快捷命令（+xxx）都要有明确分类（不靠“表外按对外处理”兜底）
	for _, c := range real {
		if len(c) != 2 || !strings.HasPrefix(c[1], "+") {
			continue
		}
		switch c[0] {
		case "im", "mail", "calendar", "approval", "task", "contact", "minutes", "vc", "wiki":
			if v := platform.ClassifyConnectorCommand(rules, c); !v.Known {
				t.Errorf("常用命令 %v 没有分类", c)
			}
		}
	}
}

// readCommandSnapshot 读真实命令清单快照（每行一条命令，空格分隔）。
func readCommandSnapshot(t *testing.T, p string) [][]string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var out [][]string
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			out = append(out, strings.Fields(l))
		}
	}
	return out
}

// 总览（guide.md）里教给助理的命令必须是真实存在的命令（飞书、钉钉有真实命令清单快照；企业微信命令目录由云端下发，离线拿不到）。
func TestConnectorGuideCommandsExist(t *testing.T) {
	snap := map[string]struct {
		file    string
		domains []string // 快照覆盖的业务域（其余不检查）
	}{
		"lark":     {"testdata/lark-cli-commands.txt", nil},
		"dingtalk": {"testdata/dws-commands.txt", []string{"chat", "calendar", "todo", "oa", "report", "doc", "contact", "mail", "ding", "drive"}},
	}
	for n, sp := range snap {
		real := readCommandSnapshot(t, sp.file)
		f := filepath.Join("connectors", n, "guide.md")
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range argvArrayRe.FindAllString(string(b), -1) {
			var argv []string
			if json.Unmarshal([]byte(m), &argv) != nil || len(argv) == 0 || strings.HasPrefix(argv[0], "-") {
				continue
			}
			if argv[0] == "schema" || (sp.domains != nil && !slices.Contains(sp.domains, argv[0])) {
				continue
			}
			var words []string
			for _, a := range argv {
				if strings.HasPrefix(a, "-") || strings.HasPrefix(a, "<") || strings.HasPrefix(a, "…") {
					break
				}
				words = append(words, a)
			}
			ok := false
			for _, c := range real {
				k := min(len(c), len(words))
				if k > 0 && slices.Equal(c[:k], words[:k]) {
					ok = true
					break
				}
			}
			if !ok {
				t.Errorf("%s: 命令 %s 在 %s 的真实命令清单里不存在", f, m, n)
			}
		}
	}
}

// 钉钉分类表按 dws 1.0.72 的 schema 核对：快照覆盖的业务域里，每条规则的命令前缀都必须真实存在。
func TestDingtalkCommandsMatchRealSchema(t *testing.T) {
	real := readCommandSnapshot(t, "testdata/dws-commands.txt")
	domains := []string{"chat", "calendar", "todo", "oa", "report", "doc", "contact", "mail", "ding", "drive"}
	cb, err := os.ReadFile("connectors/dingtalk/commands.yaml")
	if err != nil {
		t.Fatal(err)
	}
	rules, err := platform.ParseConnectorCommands(cb)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rules {
		if len(r.Match) == 0 || !slices.Contains(domains, r.Match[0]) {
			continue
		}
		ok := false
		for _, c := range real {
			if len(c) >= len(r.Match) && slices.Equal(c[:len(r.Match)], r.Match) {
				ok = true
				break
			}
		}
		if !ok {
			t.Errorf("dingtalk 规则 %v 在 dws 1.0.72 的命令清单里不存在", r.Match)
		}
	}
}
