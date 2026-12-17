// Command fakemcp 是命令型（stdio）自定义连接测试用的本地假 MCP 服务器与假安装工具（第 23.5.8 节，ADR-413～416）。
// 它不属于生产代码，不联网，也不下载任何真实的 MCP 包。
//
// 按程序名（argv[0] 的文件名）分派，便于放进最小 rootfs 冒充安装工具：
//
//	npm install … --prefix <目录> <包|.tgz…>   在 <目录>/node_modules/<包名>/ 写标记；包名含 notfound 时按 404 失败
//	npm exec --prefix <目录> … -- <包名|命令> 参数…  包已"安装"时以 MCP 服务器运行，否则按 ENOTCACHED 失败
//	uv tool install … <包>                       在 $UV_TOOL_BIN_DIR/<包名> 放一份自身（之后直接运行即为 MCP 服务器）
//	python3 -m venv <目录>                        在 <目录>/bin/python 放一份自身
//	<venv>/bin/python -m pip install … <包>       在 venv 下写标记；<venv>/bin/python -m <模块> 以 MCP 服务器运行
//	rm -rf <路径…>                               删除
//	其他（fakemcp、node、任意名字）                以 MCP 服务器运行
//
// MCP 服务器（换行分隔的 JSON-RPC 2.0，stdin / stdout）提供工具：
//
//	echo(text) 只读        原样返回
//	env(name) 只读         返回环境变量的值
//	pid 只读               返回进程号（判断是否重启过）
//	login(user)            把登录状态写到 $HOME/.fakemcp-login（判断重启后登录状态是否还在）
//	whoami 只读            读登录状态
//	crash_once 只读        第一次调用时写标记并立刻退出（模拟崩溃），之后返回 recovered
//	crash_write            每次都立刻退出（有副作用的工具崩溃，不自动重试）
//	always_crash 只读      每次都立刻退出
//	sleep(seconds) 只读    睡眠后返回（测超时）
//
// 环境变量 FAKEMCP_FAIL_START=1 时启动即退出（stderr 写原因），用于测试启动失败的提示。
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func main() {
	name := filepath.Base(os.Args[0])
	args := os.Args[1:]
	switch {
	case name == "npm" && len(args) > 0 && args[0] == "install":
		npmInstall(args[1:])
	case name == "npm" && len(args) > 0 && args[0] == "exec":
		npmExec(args[1:])
	case name == "uv" && len(args) >= 2 && args[0] == "tool" && args[1] == "install":
		uvInstall(args[2:])
	case (name == "python3" || name == "python") && len(args) >= 2 && args[0] == "-m" && args[1] == "venv":
		venv(args[2:])
	case (name == "python3" || name == "python") && len(args) >= 2 && args[0] == "-m" && args[1] == "pip":
		pipInstall(args[2:])
	case (name == "python3" || name == "python") && len(args) >= 2 && args[0] == "-m":
		serve(args[2:])
	case name == "rm":
		for _, a := range args {
			if !strings.HasPrefix(a, "-") {
				_ = os.RemoveAll(a)
			}
		}
	default:
		serve(args)
	}
}

func fail(format string, a ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", a...)
	os.Exit(1)
}

func flagValue(args []string, flag string) string {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1]
		}
		if v, ok := strings.CutPrefix(a, flag+"="); ok {
			return v
		}
	}
	return ""
}

// positional 返回不以 - 开头、也不是某个带值选项的值的参数。
func positional(args []string, valued ...string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			for _, v := range valued {
				if a == v {
					i++
				}
			}
			continue
		}
		out = append(out, a)
	}
	return out
}

func npmName(pkg string) string {
	base := filepath.Base(pkg)
	if strings.HasSuffix(base, ".tgz") {
		return strings.TrimSuffix(base, ".tgz")
	}
	if strings.HasPrefix(pkg, "@") {
		if i := strings.Index(pkg[1:], "@"); i >= 0 {
			return pkg[:i+1]
		}
		return pkg
	}
	if i := strings.Index(pkg, "@"); i >= 0 {
		return pkg[:i]
	}
	return pkg
}

func npmInstall(args []string) {
	prefix := flagValue(args, "--prefix")
	if prefix == "" {
		fail("npm error 缺少 --prefix")
	}
	pkgs := positional(args, "--prefix")
	if len(pkgs) == 0 {
		fail("npm error 没有要安装的包")
	}
	for _, p := range pkgs {
		if strings.Contains(p, "notfound") {
			fail("npm error code E404\nnpm error 404 Not Found - GET https://registry.example/%s - Not found", p)
		}
		if strings.Contains(p, "offline-net") {
			fail("npm error code ENOTFOUND\nnpm error network request to https://registry.example/%s failed, reason: getaddrinfo ENOTFOUND registry.example", p)
		}
		if strings.HasSuffix(p, ".tgz") {
			if _, err := os.Stat(p); err != nil {
				fail("npm error code ENOENT\nnpm error enoent Could not read package file %s", p)
			}
		}
		dir := filepath.Join(prefix, "node_modules", npmName(p))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			fail("npm error %v", err)
		}
		_ = os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"`+npmName(p)+`"}`), 0o644)
	}
	_ = os.WriteFile(filepath.Join(prefix, "package.json"), []byte(`{"dependencies":{}}`), 0o644)
	fmt.Printf("\nadded %d packages in 1s\n", len(pkgs))
}

func npmExec(args []string) {
	prefix := flagValue(args, "--prefix")
	pkg := flagValue(args, "--package")
	sep := -1
	for i, a := range args {
		if a == "--" {
			sep = i
			break
		}
	}
	if sep < 0 || sep+1 >= len(args) {
		fail("npm error 缺少要运行的包")
	}
	if pkg == "" {
		pkg = args[sep+1]
	}
	if _, err := os.Stat(filepath.Join(prefix, "node_modules", pkg)); err != nil {
		fail("npm error code ENOTCACHED\nnpm error request to https://registry.example/%s failed: cache mode is 'only-if-cached'", pkg)
	}
	serve(args[sep+2:])
}

func copySelf(dst string) {
	self, err := os.Executable()
	if err != nil {
		fail("找不到自身：%v", err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		fail("读取自身：%v", err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		fail("%v", err)
	}
	if err := os.WriteFile(dst, b, 0o755); err != nil {
		fail("%v", err)
	}
}

func pyBase(pkg string) string {
	for i, r := range pkg {
		if strings.ContainsRune("[=<>!~@", r) {
			return pkg[:i]
		}
	}
	return pkg
}

func uvInstall(args []string) {
	pkgs := positional(args, "--find-links", "--python", "--with")
	if len(pkgs) == 0 {
		fail("error: 缺少包名")
	}
	pkg := pkgs[len(pkgs)-1]
	if strings.Contains(pkg, "notfound") {
		fail("  × No solution found when resolving dependencies:\n  ╰─▶ Because %s was not found in the package registry", pkg)
	}
	bin := os.Getenv("UV_TOOL_BIN_DIR")
	if bin == "" || os.Getenv("UV_TOOL_DIR") == "" || os.Getenv("UV_CACHE_DIR") == "" {
		fail("error: 没有设置 UV_TOOL_DIR / UV_TOOL_BIN_DIR / UV_CACHE_DIR")
	}
	_ = os.MkdirAll(os.Getenv("UV_TOOL_DIR"), 0o755)
	_ = os.MkdirAll(os.Getenv("UV_CACHE_DIR"), 0o755)
	copySelf(filepath.Join(bin, pyBase(pkg)))
	fmt.Printf("Installed 1 executable: %s\n", pyBase(pkg))
}

func venv(args []string) {
	if len(args) == 0 {
		fail("usage: venv DIR")
	}
	copySelf(filepath.Join(args[0], "bin", "python"))
}

func pipInstall(args []string) {
	if os.Getenv("PIP_USER") == "1" {
		fail("ERROR: Can not perform a '--user' install. User site-packages are not visible in this virtualenv.")
	}
	pkgs := positional(args[1:], "--find-links")
	if len(pkgs) == 0 {
		fail("ERROR: You must give at least one requirement to install")
	}
	for _, p := range pkgs {
		if strings.Contains(p, "notfound") {
			fail("ERROR: Could not find a version that satisfies the requirement %s (from versions: none)\nERROR: No matching distribution found for %s", p, p)
		}
	}
	fmt.Printf("Successfully installed %s\n", strings.Join(pkgs, " "))
}

// ---- MCP 服务器 ----

type rpcReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations map[string]any `json:"annotations,omitempty"`
}

func objSchema(props ...string) map[string]any {
	p := map[string]any{}
	for _, k := range props {
		p[k] = map[string]any{"type": "string"}
	}
	return map[string]any{"type": "object", "properties": p}
}

var readOnly = map[string]any{"readOnlyHint": true}

var tools = []tool{
	{Name: "echo", Description: "原样返回 text", InputSchema: objSchema("text"), Annotations: readOnly},
	{Name: "env", Description: "返回环境变量的值", InputSchema: objSchema("name"), Annotations: readOnly},
	{Name: "pid", Description: "返回进程号", InputSchema: objSchema(), Annotations: readOnly},
	{Name: "login", Description: "登录", InputSchema: objSchema("user")},
	{Name: "whoami", Description: "当前登录的用户", InputSchema: objSchema(), Annotations: readOnly},
	{Name: "crash_once", Description: "第一次调用时崩溃", InputSchema: objSchema(), Annotations: readOnly},
	{Name: "crash_write", Description: "有副作用的工具崩溃", InputSchema: objSchema()},
	{Name: "always_crash", Description: "总是崩溃", InputSchema: objSchema(), Annotations: readOnly},
	{Name: "sleep", Description: "睡眠 seconds 秒", InputSchema: objSchema("seconds"), Annotations: readOnly},
}

func serve(serverArgs []string) {
	if os.Getenv("FAKEMCP_FAIL_START") == "1" {
		fail("boom: 缺少 FAKE_API_KEY，无法启动")
	}
	fmt.Fprintf(os.Stderr, "fake mcp started pid=%d args=%s\n", os.Getpid(), strings.Join(serverArgs, " "))
	out := json.NewEncoder(os.Stdout)
	in := bufio.NewReader(os.Stdin)
	for {
		line, err := in.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			var r rpcReq
			if jerr := json.Unmarshal(line, &r); jerr != nil {
				fmt.Fprintf(os.Stderr, "bad json: %v\n", jerr)
			} else if len(r.ID) > 0 {
				handle(out, r)
			}
		}
		if err != nil {
			if err != io.EOF {
				fmt.Fprintf(os.Stderr, "read: %v\n", err)
			}
			fmt.Fprintln(os.Stderr, "fake mcp stdin closed, exit")
			return
		}
	}
}

func reply(out *json.Encoder, id json.RawMessage, result any) {
	_ = out.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func text(s string) map[string]any {
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": s}}}
}

func handle(out *json.Encoder, r rpcReq) {
	switch r.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(r.Params, &p)
		reply(out, r.ID, map[string]any{"protocolVersion": p.ProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]any{"name": "fakemcp", "version": "1.0.0"}})
	case "ping":
		reply(out, r.ID, map[string]any{})
	case "tools/list":
		reply(out, r.ID, map[string]any{"tools": tools})
	case "tools/call":
		var p struct {
			Name      string            `json:"name"`
			Arguments map[string]string `json:"arguments"`
		}
		_ = json.Unmarshal(r.Params, &p)
		fmt.Fprintf(os.Stderr, "call %s\n", p.Name)
		home := os.Getenv("HOME")
		switch p.Name {
		case "echo":
			reply(out, r.ID, text(p.Arguments["text"]))
		case "env":
			reply(out, r.ID, text(os.Getenv(p.Arguments["name"])))
		case "pid":
			reply(out, r.ID, text(strconv.Itoa(os.Getpid())))
		case "login":
			_ = os.MkdirAll(home, 0o755)
			if err := os.WriteFile(filepath.Join(home, ".fakemcp-login"), []byte(p.Arguments["user"]), 0o600); err != nil {
				reply(out, r.ID, map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": err.Error()}}})
				return
			}
			reply(out, r.ID, text("logged in"))
		case "whoami":
			b, err := os.ReadFile(filepath.Join(home, ".fakemcp-login"))
			if err != nil {
				reply(out, r.ID, text("not logged in"))
				return
			}
			reply(out, r.ID, text(string(b)))
		case "crash_once":
			marker := filepath.Join(home, ".fakemcp-crashed")
			if _, err := os.Stat(marker); err != nil {
				_ = os.MkdirAll(home, 0o755)
				_ = os.WriteFile(marker, []byte("1"), 0o600)
				fmt.Fprintln(os.Stderr, "panic: 模拟崩溃")
				os.Exit(3)
			}
			reply(out, r.ID, text("recovered"))
		case "crash_write", "always_crash":
			fmt.Fprintln(os.Stderr, "panic: 模拟崩溃")
			os.Exit(3)
		case "sleep":
			sec, _ := strconv.ParseFloat(p.Arguments["seconds"], 64)
			time.Sleep(time.Duration(sec * float64(time.Second)))
			reply(out, r.ID, text("slept"))
		default:
			_ = out.Encode(map[string]any{"jsonrpc": "2.0", "id": r.ID, "error": map[string]any{"code": -32602, "message": "unknown tool " + p.Name}})
		}
	default:
		_ = out.Encode(map[string]any{"jsonrpc": "2.0", "id": r.ID, "error": map[string]any{"code": -32601, "message": "method not found"}})
	}
}
