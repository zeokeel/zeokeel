package federation

import (
	"strings"
	"testing"
)

func TestSplitCommandLine(t *testing.T) {
	cases := []struct {
		in   string
		want []string
		bad  bool
	}{
		{in: `npx -y @modelcontextprotocol/server-filesystem /mnt/workspace`, want: []string{"npx", "-y", "@modelcontextprotocol/server-filesystem", "/mnt/workspace"}},
		{in: `  uvx   mcp-server-fetch  `, want: []string{"uvx", "mcp-server-fetch"}},
		{in: `node "my server.js" --name 'a b' c\ d`, want: []string{"node", "my server.js", "--name", "a b", "c d"}},
		{in: `python -m srv "x\"y"`, want: []string{"python", "-m", "srv", `x"y`}},
		{in: "npx -y a \\\n  --flag", want: []string{"npx", "-y", "a", "--flag"}},
		{in: `node "unterminated`, bad: true},
		{in: `   `, want: nil},
	}
	for _, c := range cases {
		got, err := splitCommandLine(c.in)
		if c.bad {
			if err == nil {
				t.Errorf("%q 应报错", c.in)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%q: %v", c.in, err)
		}
		if strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("%q → %q，期望 %q", c.in, got, c.want)
		}
	}
}

func TestParseStdioCommandKinds(t *testing.T) {
	cases := []struct {
		in                          string
		kind, pkg, bin, module, cmd string
		args                        []string
		env                         map[string]string
	}{
		{in: `npx -y @modelcontextprotocol/server-filesystem /mnt/workspace /tmp`, kind: StdioKindNPM,
			pkg: "@modelcontextprotocol/server-filesystem", args: []string{"/mnt/workspace", "/tmp"}},
		{in: `npx --yes mcp-remote@0.1.2 https://x`, kind: StdioKindNPM, pkg: "mcp-remote@0.1.2", args: []string{"https://x"}},
		{in: `npx -y -p @scope/tools mcp-tool --port 1`, kind: StdioKindNPM, pkg: "@scope/tools", bin: "mcp-tool", args: []string{"--port", "1"}},
		{in: `npx --package=@scope/tools mcp-tool`, kind: StdioKindNPM, pkg: "@scope/tools", bin: "mcp-tool", args: nil},
		{in: `uvx mcp-server-fetch`, kind: StdioKindUV, pkg: "mcp-server-fetch", bin: "mcp-server-fetch"},
		{in: `uvx mcp-server-time@1.2.0 --local-timezone Asia/Shanghai`, kind: StdioKindUV, pkg: "mcp-server-time@1.2.0", bin: "mcp-server-time",
			args: []string{"--local-timezone", "Asia/Shanghai"}},
		{in: `uvx --from git-mcp==0.3 mcp-git --repo .`, kind: StdioKindUV, pkg: "git-mcp==0.3", bin: "mcp-git", args: []string{"--repo", "."}},
		{in: `uv tool run mcp-server-fetch`, kind: StdioKindUV, pkg: "mcp-server-fetch", bin: "mcp-server-fetch"},
		{in: `python -m mcp_server_time --tz UTC`, kind: StdioKindPython, pkg: "mcp-server-time", module: "mcp_server_time", args: []string{"--tz", "UTC"}},
		{in: `python3 -m my.pkg.server`, kind: StdioKindPython, pkg: "my-pkg-server", module: "my.pkg.server"},
		{in: `node build/index.js --stdio`, kind: StdioKindNode, cmd: "node", args: []string{"/mnt/workspace/build/index.js", "--stdio"}},
		{in: `node /mnt/workspace/a.js`, kind: StdioKindNode, cmd: "node", args: []string{"/mnt/workspace/a.js"}},
		{in: `my-mcp-server --stdio`, kind: StdioKindCommand, cmd: "my-mcp-server", args: []string{"--stdio"}},
		{in: `API_KEY=abc DEBUG=1 npx -y srv`, kind: StdioKindNPM, pkg: "srv", env: map[string]string{"API_KEY": "abc", "DEBUG": "1"}},
	}
	for _, c := range cases {
		r, err := ParseStdioInput(c.in, "")
		if err != nil {
			t.Fatalf("%q: %v", c.in, err)
		}
		s := r.Spec
		if s.Kind != c.kind || s.Package != c.pkg || s.Bin != c.bin || s.Module != c.module {
			t.Errorf("%q → kind=%s pkg=%s bin=%s module=%s", c.in, s.Kind, s.Package, s.Bin, s.Module)
		}
		if c.cmd != "" && s.Command != c.cmd {
			t.Errorf("%q → command=%s，期望 %s", c.in, s.Command, c.cmd)
		}
		if strings.Join(s.Args, "|") != strings.Join(c.args, "|") {
			t.Errorf("%q → args=%q，期望 %q", c.in, s.Args, c.args)
		}
		for k, v := range c.env {
			if r.Env[k] != v {
				t.Errorf("%q → env[%s]=%q，期望 %q", c.in, k, r.Env[k], v)
			}
		}
	}
}

func TestParseStdioRejects(t *testing.T) {
	for _, in := range []string{
		``,
		`npx -y`,                  // 没有包名
		`npx --registry x foo`,    // 不认识的选项
		`uvx`,                     // 没有包名
		`python -m`,               // 没有模块
		`python -m 'bad module!'`, // 模块名非法
		`npx -y "bad pkg name"`,   // 包名非法
		`{"command": ""}`,         // 空命令
		`{"mcpServers": {}}`,      // 没有服务
		`{"command": "npx", "args": "not-array"}`,
		`{"command":"npx","args":["-y","a"],"env":{"1BAD":"x"}}`,
	} {
		if _, err := ParseStdioInput(in, ""); err == nil {
			t.Errorf("%q 应报错", in)
		}
	}
}

func TestParseStdioJSONSnippets(t *testing.T) {
	// 1) 单个服务对象
	r, err := ParseStdioInput(`{"command":"npx","args":["-y","@acme/mcp"],"env":{"ACME_TOKEN":"t-1"}}`, "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Spec.Kind != StdioKindNPM || r.Spec.Package != "@acme/mcp" || r.Env["ACME_TOKEN"] != "t-1" || r.Title != "" {
		t.Fatalf("单个对象：%+v", r)
	}
	// 2) 外层 mcpServers（Claude Desktop / Cursor 常见写法）：取第一个，名称作为建议标题
	snippet := `{
	  "mcpServers": {
	    "filesystem": {"command": "npx", "args": ["-y", "@modelcontextprotocol/server-filesystem", "/mnt/workspace"]},
	    "fetch": {"type": "stdio", "command": "uvx", "args": ["mcp-server-fetch"], "env": {"X": "1"}}
	  }
	}`
	r, err = ParseStdioInput(snippet, "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Title != "filesystem" || r.Spec.Kind != StdioKindNPM || strings.Join(r.Choices, ",") != "filesystem,fetch" {
		t.Fatalf("mcpServers 第一个：%+v", r)
	}
	r, err = ParseStdioInput(snippet, "fetch")
	if err != nil {
		t.Fatal(err)
	}
	if r.Title != "fetch" || r.Spec.Kind != StdioKindUV || r.Env["X"] != "1" {
		t.Fatalf("mcpServers 选 fetch：%+v", r)
	}
	// 3) VS Code 的 servers 写法
	r, err = ParseStdioInput(`{"servers":{"time":{"command":"python","args":["-m","mcp_server_time"]}}}`, "")
	if err != nil || r.Spec.Kind != StdioKindPython || r.Title != "time" {
		t.Fatalf("servers 写法：%+v %v", r, err)
	}
	// 4) 只复制了内层一段 "name": {...}
	r, err = ParseStdioInput(`"github": {"command": "npx", "args": ["-y", "@modelcontextprotocol/server-github"], "env": {"GITHUB_PERSONAL_ACCESS_TOKEN": "ghp_x"}},`, "")
	if err != nil || r.Title != "github" || r.Env["GITHUB_PERSONAL_ACCESS_TOKEN"] != "ghp_x" {
		t.Fatalf("内层片段：%+v %v", r, err)
	}
	// 5) 网络地址的配置：提示改用网络地址方式
	r, err = ParseStdioInput(`{"mcpServers":{"remote":{"url":"https://mcp.example.com/mcp"}}}`, "")
	if err != nil || r.RemoteURL != "https://mcp.example.com/mcp" || r.Title != "remote" {
		t.Fatalf("远程配置：%+v %v", r, err)
	}
}

func TestStdioCommandLineRoundTrip(t *testing.T) {
	r, err := ParseStdioInput(`npx -y @acme/mcp "a b"`, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Spec.CommandLine(); got != `npx -y @acme/mcp 'a b'` {
		t.Fatalf("CommandLine = %q", got)
	}
}

func TestPlanStdioNPM(t *testing.T) {
	r, _ := ParseStdioInput(`npx -y @acme/server-demo@1.0.0 --root /mnt/workspace`, "")
	p, err := PlanStdio(r.Spec, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if p.Dir != "/mnt/workspace/.zeokeel/mcp/demo" {
		t.Fatalf("Dir = %s", p.Dir)
	}
	if len(p.Install) != 2 {
		t.Fatalf("install 步骤：%+v", p.Install)
	}
	if got := strings.Join(p.Install[0].Argv, " "); got != "rm -rf /mnt/workspace/.zeokeel/mcp/demo/npm" {
		t.Fatalf("清理：%s", got)
	}
	if got := strings.Join(p.Install[1].Argv, " "); got != "npm install --no-audit --no-fund --prefix /mnt/workspace/.zeokeel/mcp/demo/npm @acme/server-demo@1.0.0" {
		t.Fatalf("安装：%s", got)
	}
	if got := strings.Join(p.Launch, " "); got != "npm exec --prefix /mnt/workspace/.zeokeel/mcp/demo/npm --offline --yes -- @acme/server-demo --root /mnt/workspace" {
		t.Fatalf("启动：%s", got)
	}
	if !hasEnvPrefix(p.Env, "PATH=/mnt/workspace/.zeokeel/mcp/demo/npm/node_modules/.bin:") {
		t.Fatalf("启动 PATH：%v", p.Env)
	}
	// -p 形式：--package 加命令名
	r, _ = ParseStdioInput(`npx -y -p @scope/tools mcp-tool x`, "")
	p, _ = PlanStdio(r.Spec, "tools")
	if got := strings.Join(p.Launch, " "); got != "npm exec --prefix /mnt/workspace/.zeokeel/mcp/tools/npm --offline --yes --package @scope/tools -- mcp-tool x" {
		t.Fatalf("-p 启动：%s", got)
	}
	// 离线安装包：安装本地文件
	s := r.Spec
	s.Offline = []string{"uploads/scope-tools-1.0.0.tgz"}
	p, _ = PlanStdio(s, "tools")
	if got := strings.Join(p.Install[1].Argv, " "); got != "npm install --no-audit --no-fund --prefix /mnt/workspace/.zeokeel/mcp/tools/npm /mnt/workspace/uploads/scope-tools-1.0.0.tgz" {
		t.Fatalf("离线安装：%s", got)
	}
}

func TestPlanStdioUVAndPython(t *testing.T) {
	r, _ := ParseStdioInput(`uvx --from git-mcp==0.3 mcp-git --repo .`, "")
	p, err := PlanStdio(r.Spec, "git")
	if err != nil {
		t.Fatal(err)
	}
	dir := "/mnt/workspace/.zeokeel/mcp/git"
	if got := strings.Join(p.Install[len(p.Install)-1].Argv, " "); got != "uv tool install git-mcp==0.3" {
		t.Fatalf("uv 安装：%s", got)
	}
	for _, want := range []string{"UV_TOOL_DIR=" + dir + "/uv/tools", "UV_TOOL_BIN_DIR=" + dir + "/uv/bin", "UV_CACHE_DIR=" + dir + "/uv/cache"} {
		if !hasEnvPrefix(p.Install[len(p.Install)-1].Env, want) {
			t.Fatalf("uv 安装环境缺 %s：%v", want, p.Install[len(p.Install)-1].Env)
		}
	}
	if got := strings.Join(p.Launch, " "); got != dir+"/uv/bin/mcp-git --repo ." {
		t.Fatalf("uv 启动：%s", got)
	}
	// 离线：--no-index + --find-links 安装包所在目录
	s := r.Spec
	s.Offline = []string{"uploads/whl/git_mcp-0.3-py3-none-any.whl", "uploads/whl/dep-1.0-py3-none-any.whl"}
	p, _ = PlanStdio(s, "git")
	if got := strings.Join(p.Install[len(p.Install)-1].Argv, " "); got != "uv tool install --no-index --find-links /mnt/workspace/uploads/whl git-mcp==0.3" {
		t.Fatalf("uv 离线：%s", got)
	}

	r, _ = ParseStdioInput(`python -m mcp_server_time --tz UTC`, "")
	p, _ = PlanStdio(r.Spec, "time")
	dir = "/mnt/workspace/.zeokeel/mcp/time"
	steps := []string{}
	for _, st := range p.Install {
		steps = append(steps, strings.Join(st.Argv, " "))
	}
	want := []string{"rm -rf " + dir + "/venv", "python3 -m venv " + dir + "/venv",
		dir + "/venv/bin/python -m pip install --disable-pip-version-check mcp-server-time"}
	if strings.Join(steps, "\n") != strings.Join(want, "\n") {
		t.Fatalf("python 安装：\n%s", strings.Join(steps, "\n"))
	}
	if !hasEnvPrefix(p.Install[2].Env, "PIP_USER=0") {
		t.Fatalf("虚拟环境里必须关掉 PIP_USER：%v", p.Install[2].Env)
	}
	if got := strings.Join(p.Launch, " "); got != dir+"/venv/bin/python -m mcp_server_time --tz UTC" {
		t.Fatalf("python 启动：%s", got)
	}
}

func TestPlanStdioNoInstallKinds(t *testing.T) {
	for _, in := range []string{`node build/index.js`, `my-mcp --stdio`} {
		r, _ := ParseStdioInput(in, "")
		p, err := PlanStdio(r.Spec, "x")
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Install) != 0 {
			t.Fatalf("%q 不需要安装：%+v", in, p.Install)
		}
		if p.Launch[0] != r.Spec.Command {
			t.Fatalf("%q 启动：%v", in, p.Launch)
		}
	}
}

func TestStdioEnvValidation(t *testing.T) {
	if err := checkStdioEnv(map[string]string{"GOOD_1": "x", "_ok": "y"}); err != nil {
		t.Fatal(err)
	}
	for _, env := range []map[string]string{
		{"1BAD": "x"},
		{"A-B": "x"},
		{"ZEOKEEL_X": "x"},
		{"A": strings.Repeat("x", 5000)},
	} {
		if err := checkStdioEnv(env); err == nil {
			t.Errorf("%v 应报错", env)
		}
	}
	big := map[string]string{}
	for i := 0; i < 31; i++ {
		big["K"+strings.Repeat("A", i+1)] = "v"
	}
	if err := checkStdioEnv(big); err == nil {
		t.Error("超过 30 个变量应报错")
	}
}

func TestStdioOfflineValidation(t *testing.T) {
	r, _ := ParseStdioInput(`npx -y srv`, "")
	s := r.Spec
	for _, bad := range [][]string{{"../etc/passwd"}, {"/abs/x.tgz"}, {"a/../../b.tgz"}, {""}, {"x.exe"}} {
		s.Offline = bad
		if err := s.Validate(); err == nil {
			t.Errorf("离线包 %v 应报错", bad)
		}
	}
	s.Offline = []string{"uploads/srv-1.0.0.tgz"}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	// 不需要安装的类型不能带离线包
	r, _ = ParseStdioInput(`my-mcp`, "")
	s = r.Spec
	s.Offline = []string{"uploads/a.tgz"}
	if err := s.Validate(); err == nil {
		t.Fatal("命令类型不能带离线包")
	}
}

func hasEnvPrefix(env []string, prefix string) bool {
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return true
		}
	}
	return false
}
