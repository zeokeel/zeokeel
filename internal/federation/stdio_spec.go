package federation

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// 命令型（stdio）自定义连接的输入解析与安装 / 启动计划（规格第 23.5.8 节，ADR-413）。
//
// 员工填一行命令（npx -y …、uvx …、python -m …、node xxx.js 或任意命令），或粘贴别处常见的 JSON 配置片段
// （{"command","args","env"}、外面再包一层 mcpServers / servers，或只复制了内层的 "名称": {…}）。
// 解析得到 StdioSpec（不含密钥）与环境变量（密钥，另行加密保存）；PlanStdio 按类型给出在员工沙箱里执行的
// 安装步骤与启动命令——全部是 argv，不经过 shell。安装位置固定为工作区 .zeokeel/mcp/<短名>/（持久）。

// 命令型连接的类型。
const (
	StdioKindNPM     = "npm"     // npx 包：npm install --prefix <目录>/npm，启动用 npm exec --offline
	StdioKindUV      = "uv"      // uvx 包：uv tool install（工具目录、命令目录与缓存都在 <目录>/uv）
	StdioKindPython  = "python"  // python -m 模块：<目录>/venv 虚拟环境 + pip install
	StdioKindNode    = "node"    // node 脚本：工作区里的脚本，不安装
	StdioKindCommand = "command" // 其他命令：管理员预装或员工自己装好的程序，不安装
)

const (
	// StdioWorkspace 是沙箱内的工作区根。
	StdioWorkspace = "/mnt/workspace"
	// stdioInstallRoot 是命令型连接的安装根（相对工作区）。
	stdioInstallRoot = ".zeokeel/mcp"

	maxStdioArgs     = 64
	maxStdioArgLen   = 1000
	maxStdioEnv      = 30
	maxStdioEnvValue = 4096
	maxStdioOffline  = 20
	maxStdioInput    = 20000

	// stdioDefaultPath 与沙箱默认 PATH 一致（internal/sandbox.buildEnv，HOME 在工作区 .home）；npm 启动时在前面加上本连接的 bin 目录。
	stdioDefaultPath = "/mnt/workspace/.home/.npm-global/bin:/mnt/workspace/.home/.local/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
)

var (
	stdioEnvNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	// npm 包：可带作用域与版本（@scope/name@1.2.3、name@latest）。
	stdioNPMPkgRe = regexp.MustCompile(`^(@[A-Za-z0-9][A-Za-z0-9._~-]*/)?[A-Za-z0-9][A-Za-z0-9._~-]*(@[A-Za-z0-9.^~<>=*|+_-]+)?$`)
	// Python 包（PEP 508 的常见子集）：名称、可选 [extras]、可选版本约束或 @版本。
	stdioPyPkgRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*(\[[A-Za-z0-9._,-]+\])?(([=<>!~]=?|@)[A-Za-z0-9.*+!_-]+)?$`)
	// 命令名 / 可执行名。
	stdioBinRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)
	stdioModuleRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)*$`)
	// uv 的 Python 版本选项。
	stdioPyVerRe = regexp.MustCompile(`^[A-Za-z0-9.@_-]{1,40}$`)
)

// StdioSpec 是一个命令型连接的定义（不含环境变量的值）。
type StdioSpec struct {
	Kind    string   `json:"kind"`
	Command string   `json:"command"`        // 员工写的命令（npx / uvx / python3 / node / 其他）
	Args    []string `json:"args,omitempty"` // 传给服务本身的参数（npm/uv/python 不含包名与 npx 自己的选项；node 第一个是脚本绝对路径）
	// Package 是要安装的包（npm / uv / python；可带版本）。
	Package string `json:"package,omitempty"`
	// Bin 是 npm -p 形式或 uv 的可执行名。
	Bin string `json:"bin,omitempty"`
	// With 是 uvx --with 的附加包。
	With []string `json:"with,omitempty"`
	// Python 是 uvx --python 指定的 Python 版本。
	Python string `json:"python,omitempty"`
	// Module 是 python -m 的模块。
	Module string `json:"module,omitempty"`
	// Offline 是离线安装包（工作区相对路径，员工先在"我的文件"上传）。
	Offline []string `json:"offline,omitempty"`
}

// StdioParseResult 是解析一段输入的结果。
type StdioParseResult struct {
	Spec StdioSpec `json:"spec"`
	// Env 是片段里带的环境变量（或命令前的 KEY=VALUE）；员工自己粘贴的内容，原样回给界面填表。
	Env map[string]string `json:"env"`
	// Title 是片段里的服务名称（mcpServers 的键），作为建议的连接名称。
	Title string `json:"title,omitempty"`
	// Choices 是片段里的全部服务名称（多于一个时让员工选）。
	Choices []string `json:"choices,omitempty"`
	// RemoteURL 非空表示片段是网络地址连接（url），界面改用"网络地址"方式。
	RemoteURL string `json:"remoteUrl,omitempty"`
}

// StdioStep 是一步安装命令（在员工沙箱里执行；Env 追加到沙箱默认环境）。
type StdioStep struct {
	Label string   `json:"label"`
	Argv  []string `json:"argv"`
	Env   []string `json:"env,omitempty"`
}

// StdioPlan 是一个命令型连接的安装与启动计划。
type StdioPlan struct {
	Dir     string      `json:"dir"`     // 沙箱内安装目录：/mnt/workspace/.zeokeel/mcp/<短名>
	Install []StdioStep `json:"install"` // 安装步骤（不需要安装的类型为空）
	Launch  []string    `json:"launch"`  // 启动命令
	Env     []string    `json:"env"`     // 启动时追加的环境变量（不含员工填写的）
	WorkDir string      `json:"workDir"` // 启动时的工作目录（工作区根）
}

// stdioInputError 是员工输入不合法（业务化原因）。
type stdioInputError struct{ msg string }

func (e *stdioInputError) Error() string { return e.msg }

func stdioBad(format string, a ...any) error { return &stdioInputError{msg: fmt.Sprintf(format, a...)} }

// isStdioInputError 报告是否为输入错误（映射为 invalid_input）。
func isStdioInputError(err error) bool {
	var e *stdioInputError
	return errors.As(err, &e)
}

// splitCommandLine 按常见 shell 规则切分一行命令：空白分隔、单引号原样、双引号内支持 \" \\ \$ \`、反斜杠转义、行尾 \ 续行。
// 不做变量展开与通配。引号不配对时报错。
func splitCommandLine(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	inWord := false
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case r == '\'':
			inWord = true
			j := i + 1
			for j < len(rs) && rs[j] != '\'' {
				cur.WriteRune(rs[j])
				j++
			}
			if j >= len(rs) {
				return nil, stdioBad("命令里的单引号没有配对")
			}
			i = j
		case r == '"':
			inWord = true
			j := i + 1
			for j < len(rs) && rs[j] != '"' {
				if rs[j] == '\\' && j+1 < len(rs) && strings.ContainsRune("\"\\$`", rs[j+1]) {
					j++
				}
				cur.WriteRune(rs[j])
				j++
			}
			if j >= len(rs) {
				return nil, stdioBad("命令里的双引号没有配对")
			}
			i = j
		case r == '\\':
			if i+1 < len(rs) {
				if rs[i+1] == '\n' { // 续行
					i++
					continue
				}
				if rs[i+1] == '\r' && i+2 < len(rs) && rs[i+2] == '\n' {
					i += 2
					continue
				}
				inWord = true
				cur.WriteRune(rs[i+1])
				i++
			}
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			if inWord {
				out = append(out, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			inWord = true
			cur.WriteRune(r)
		}
	}
	if inWord {
		out = append(out, cur.String())
	}
	return out, nil
}

// quoteArg 按 POSIX shell 规则必要时给参数加单引号（仅用于展示）。
func quoteArg(a string) string {
	if a == "" {
		return "''"
	}
	if strings.IndexFunc(a, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("@%+=:,./_-", r))
	}) < 0 {
		return a
	}
	return "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
}

// CommandLine 还原为一行命令（展示用；与员工输入语义一致）。
func (s StdioSpec) CommandLine() string {
	var argv []string
	switch s.Kind {
	case StdioKindNPM:
		argv = []string{s.Command, "-y"}
		if s.Bin != "" {
			argv = append(argv, "-p", s.Package, s.Bin)
		} else {
			argv = append(argv, s.Package)
		}
	case StdioKindUV:
		argv = []string{s.Command}
		if s.Python != "" {
			argv = append(argv, "--python", s.Python)
		}
		for _, w := range s.With {
			argv = append(argv, "--with", w)
		}
		if s.Bin != "" && s.Bin != stdioPkgBase(s.Package) {
			argv = append(argv, "--from", s.Package, s.Bin)
		} else {
			argv = append(argv, s.Package)
		}
	case StdioKindPython:
		argv = []string{s.Command, "-m", s.Module}
	default:
		argv = []string{s.Command}
	}
	argv = append(argv, s.Args...)
	q := make([]string, len(argv))
	for i, a := range argv {
		q[i] = quoteArg(a)
	}
	return strings.Join(q, " ")
}

// stdioNPMName 去掉 npm 包的版本部分（@scope/name@1 → @scope/name）。
func stdioNPMName(pkg string) string {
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

// stdioPkgBase 去掉 Python 包的 extras 与版本（name[x]==1 → name；name@1 → name）。
func stdioPkgBase(pkg string) string {
	end := len(pkg)
	for i, r := range pkg {
		if strings.ContainsRune("[=<>!~@", r) {
			end = i
			break
		}
	}
	return pkg[:end]
}

// ParseStdioInput 解析员工输入的一行命令或 JSON 配置片段。pick 为片段里有多个服务时选中的名称（空取第一个）。
func ParseStdioInput(input, pick string) (StdioParseResult, error) {
	in := strings.TrimSpace(input)
	if in == "" {
		return StdioParseResult{}, stdioBad("请填写启动命令，或粘贴配置片段")
	}
	if len(in) > maxStdioInput {
		return StdioParseResult{}, stdioBad("内容太长（最多 %d 个字符）", maxStdioInput)
	}
	if strings.HasPrefix(in, "{") || strings.HasPrefix(in, `"`) && strings.Contains(in, "{") {
		return parseStdioJSON(in, pick)
	}
	argv, err := splitCommandLine(in)
	if err != nil {
		return StdioParseResult{}, err
	}
	env := map[string]string{}
	for len(argv) > 0 {
		k, v, ok := strings.Cut(argv[0], "=")
		if !ok || !stdioEnvNameRe.MatchString(k) {
			break
		}
		env[k] = v
		argv = argv[1:]
	}
	if err := checkStdioEnv(env); err != nil {
		return StdioParseResult{}, err
	}
	spec, err := specFromArgv(argv)
	if err != nil {
		return StdioParseResult{}, err
	}
	return StdioParseResult{Spec: spec, Env: env}, nil
}

// stdioJSONServer 是配置片段里的一个服务。
type stdioJSONServer struct {
	Command *string           `json:"command"`
	Args    json.RawMessage   `json:"args"`
	Env     map[string]any    `json:"env"`
	URL     string            `json:"url"`
	Type    string            `json:"type"`
	Headers map[string]string `json:"headers"`
}

func parseStdioJSON(in, pick string) (StdioParseResult, error) {
	in = strings.TrimSuffix(strings.TrimSpace(in), ",")
	if strings.HasPrefix(in, `"`) {
		in = "{" + in + "}" // 只复制了内层的 "名称": {…}
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(in), &top); err != nil {
		return StdioParseResult{}, stdioBad("配置片段不是合法的 JSON：请检查括号与逗号是否完整")
	}
	// 外层：mcpServers（Claude Desktop、Cursor 等）或 servers（VS Code）；或者是单个服务；或者是 {"名称": {服务}}。
	var servers map[string]json.RawMessage
	var order []string
	for _, key := range []string{"mcpServers", "servers", "mcp_servers"} {
		if raw, ok := top[key]; ok {
			if err := json.Unmarshal(raw, &servers); err != nil {
				return StdioParseResult{}, stdioBad("配置片段里的 %s 应该是 {名称: 配置} 的形式", key)
			}
			order = jsonKeyOrder(raw)
			break
		}
	}
	if servers == nil {
		if _, ok := top["command"]; ok {
			return stdioFromServer(top, "", nil)
		}
		if _, ok := top["url"]; ok {
			return stdioFromServer(top, "", nil)
		}
		// {"名称": {服务}}：每个值都是对象才算
		servers = map[string]json.RawMessage{}
		for k, v := range top {
			if len(v) > 0 && v[0] == '{' {
				servers[k] = v
			}
		}
		order = jsonKeyOrder(json.RawMessage(in))
	}
	names := make([]string, 0, len(servers))
	for _, k := range order {
		if _, ok := servers[k]; ok && !slices.Contains(names, k) {
			names = append(names, k)
		}
	}
	if len(names) == 0 {
		return StdioParseResult{}, stdioBad("配置片段里没有找到任何服务")
	}
	name := names[0]
	if pick != "" {
		if _, ok := servers[pick]; !ok {
			return StdioParseResult{}, stdioBad("配置片段里没有名为 %q 的服务", pick)
		}
		name = pick
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(servers[name], &obj); err != nil {
		return StdioParseResult{}, stdioBad("服务 %q 的配置应该是一个对象", name)
	}
	var choices []string
	if len(names) > 1 {
		choices = names
	}
	return stdioFromServer(obj, name, choices)
}

func stdioFromServer(obj map[string]json.RawMessage, name string, choices []string) (StdioParseResult, error) {
	raw, _ := json.Marshal(obj)
	var srv stdioJSONServer
	if err := json.Unmarshal(raw, &srv); err != nil {
		return StdioParseResult{}, stdioBad("配置片段格式不对：command 应为文字、args 应为文字列表、env 应为 {名称: 值}")
	}
	if srv.Command == nil && strings.TrimSpace(srv.URL) != "" {
		return StdioParseResult{Title: name, Choices: choices, RemoteURL: strings.TrimSpace(srv.URL), Env: map[string]string{}}, nil
	}
	if srv.Command == nil || strings.TrimSpace(*srv.Command) == "" {
		return StdioParseResult{}, stdioBad("配置片段里缺少 command（要运行的命令）")
	}
	var args []string
	if len(srv.Args) > 0 && string(srv.Args) != "null" {
		if err := json.Unmarshal(srv.Args, &args); err != nil {
			return StdioParseResult{}, stdioBad("配置片段里的 args 应该是文字列表")
		}
	}
	env := map[string]string{}
	for k, v := range srv.Env {
		switch x := v.(type) {
		case string:
			env[k] = x
		case float64, bool:
			env[k] = fmt.Sprint(x)
		default:
			return StdioParseResult{}, stdioBad("环境变量 %s 的值应该是文字", k)
		}
	}
	if err := checkStdioEnv(env); err != nil {
		return StdioParseResult{}, err
	}
	// command 里偶尔带参数（"npx -y foo"）：按命令行切开再接上 args。
	head, err := splitCommandLine(*srv.Command)
	if err != nil {
		return StdioParseResult{}, err
	}
	spec, err := specFromArgv(append(head, args...))
	if err != nil {
		return StdioParseResult{}, err
	}
	return StdioParseResult{Spec: spec, Env: env, Title: name, Choices: choices}, nil
}

// jsonKeyOrder 返回 JSON 对象顶层键的原始顺序（map 不保序；员工看到的顺序应与片段一致）。
func jsonKeyOrder(raw json.RawMessage) []string {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	var keys []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return keys
		}
		k, ok := tok.(string)
		if !ok {
			return keys
		}
		keys = append(keys, k)
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return keys
		}
	}
	return keys
}

// specFromArgv 识别常见写法：npx、uvx / uv tool run、python -m、node 脚本，其他按普通命令。
func specFromArgv(argv []string) (StdioSpec, error) {
	if len(argv) == 0 {
		return StdioSpec{}, stdioBad("请填写启动命令")
	}
	if len(argv) > maxStdioArgs {
		return StdioSpec{}, stdioBad("参数太多（最多 %d 个）", maxStdioArgs)
	}
	for _, a := range argv {
		if len(a) > maxStdioArgLen || strings.ContainsRune(a, 0) {
			return StdioSpec{}, stdioBad("有参数太长或含非法字符（每个最多 %d 个字符）", maxStdioArgLen)
		}
	}
	cmd := argv[0]
	base := path.Base(cmd)
	rest := argv[1:]
	var spec StdioSpec
	var err error
	switch {
	case base == "npx":
		spec, err = parseNPX(cmd, rest)
	case base == "uvx":
		spec, err = parseUVX(cmd, rest)
	case base == "uv" && len(rest) >= 2 && rest[0] == "tool" && rest[1] == "run":
		spec, err = parseUVX("uvx", rest[2:])
	case (base == "python" || base == "python3") && len(rest) >= 1 && rest[0] == "-m":
		spec, err = parsePythonM(cmd, rest[1:])
	case base == "node" && len(rest) >= 1 && !strings.HasPrefix(rest[0], "-"):
		script := rest[0]
		if !path.IsAbs(script) {
			script = path.Join(StdioWorkspace, script)
		}
		spec = StdioSpec{Kind: StdioKindNode, Command: cmd, Args: append([]string{path.Clean(script)}, rest[1:]...)}
	default:
		spec = StdioSpec{Kind: StdioKindCommand, Command: cmd, Args: rest}
	}
	if err != nil {
		return StdioSpec{}, err
	}
	if len(spec.Args) == 0 {
		spec.Args = nil
	}
	return spec, spec.Validate()
}

func parseNPX(cmd string, rest []string) (StdioSpec, error) {
	s := StdioSpec{Kind: StdioKindNPM, Command: cmd}
	i := 0
	for ; i < len(rest); i++ {
		a := rest[i]
		switch {
		case a == "-y" || a == "--yes" || a == "-q" || a == "--quiet" || a == "--no-install" || a == "--prefer-online" || a == "--prefer-offline":
		case a == "-p" || a == "--package":
			if i+1 >= len(rest) {
				return s, stdioBad("npx 的 %s 后面需要写包名", a)
			}
			s.Package = rest[i+1]
			i++
		case strings.HasPrefix(a, "--package="):
			s.Package = strings.TrimPrefix(a, "--package=")
		case strings.HasPrefix(a, "-"):
			return s, stdioBad("暂不支持 npx 的选项 %s；请只保留 -y 和包名", a)
		default:
			goto positional
		}
	}
positional:
	if i >= len(rest) {
		return s, stdioBad("npx 后面需要写要运行的包名，例如 npx -y @modelcontextprotocol/server-filesystem")
	}
	if s.Package != "" {
		s.Bin = rest[i]
	} else {
		s.Package = rest[i]
	}
	s.Args = rest[i+1:]
	return s, nil
}

func parseUVX(cmd string, rest []string) (StdioSpec, error) {
	s := StdioSpec{Kind: StdioKindUV, Command: cmd}
	from := ""
	i := 0
	for ; i < len(rest); i++ {
		a := rest[i]
		val := func() (string, error) {
			if i+1 >= len(rest) {
				return "", stdioBad("uvx 的 %s 后面需要写值", a)
			}
			i++
			return rest[i], nil
		}
		var err error
		switch {
		case a == "--from":
			from, err = val()
		case strings.HasPrefix(a, "--from="):
			from = strings.TrimPrefix(a, "--from=")
		case a == "--with":
			var w string
			w, err = val()
			s.With = append(s.With, w)
		case a == "--python" || a == "-p":
			s.Python, err = val()
		case a == "-q" || a == "--quiet":
		case strings.HasPrefix(a, "-"):
			return s, stdioBad("暂不支持 uvx 的选项 %s；可以用 --from、--with、--python", a)
		default:
			goto positional
		}
		if err != nil {
			return s, err
		}
	}
positional:
	if i >= len(rest) {
		return s, stdioBad("uvx 后面需要写要运行的包名，例如 uvx mcp-server-fetch")
	}
	if from != "" {
		s.Package, s.Bin = from, rest[i]
	} else {
		s.Package, s.Bin = rest[i], stdioPkgBase(rest[i])
	}
	s.Args = rest[i+1:]
	return s, nil
}

func parsePythonM(cmd string, rest []string) (StdioSpec, error) {
	if len(rest) == 0 || strings.TrimSpace(rest[0]) == "" {
		return StdioSpec{}, stdioBad("python -m 后面需要写模块名，例如 python -m mcp_server_time")
	}
	mod := rest[0]
	if !stdioModuleRe.MatchString(mod) {
		return StdioSpec{}, stdioBad("模块名 %q 不合法", mod)
	}
	return StdioSpec{Kind: StdioKindPython, Command: cmd, Module: mod,
		Package: strings.NewReplacer("_", "-", ".", "-").Replace(mod), Args: rest[1:]}, nil
}

// Validate 校验定义（解析后与员工修改包名 / 离线包后都要调用）。
func (s StdioSpec) Validate() error {
	if strings.TrimSpace(s.Command) == "" {
		return stdioBad("请填写启动命令")
	}
	if len(s.Args) > maxStdioArgs {
		return stdioBad("参数太多（最多 %d 个）", maxStdioArgs)
	}
	for _, a := range append([]string{s.Command}, s.Args...) {
		if len(a) > maxStdioArgLen || strings.ContainsRune(a, 0) {
			return stdioBad("有参数太长或含非法字符（每个最多 %d 个字符）", maxStdioArgLen)
		}
	}
	if strings.Contains(s.Command, "/") && !path.IsAbs(s.Command) {
		return stdioBad("命令 %q 含路径时需要写绝对路径（工作区是 %s）", s.Command, StdioWorkspace)
	}
	switch s.Kind {
	case StdioKindNPM:
		if !stdioNPMPkgRe.MatchString(s.Package) {
			return stdioBad("npm 包名 %q 不合法", s.Package)
		}
		if s.Bin != "" && !stdioBinRe.MatchString(s.Bin) {
			return stdioBad("命令名 %q 不合法", s.Bin)
		}
	case StdioKindUV:
		if !stdioPyPkgRe.MatchString(s.Package) {
			return stdioBad("Python 包名 %q 不合法", s.Package)
		}
		if !stdioBinRe.MatchString(s.Bin) {
			return stdioBad("命令名 %q 不合法", s.Bin)
		}
		for _, w := range s.With {
			if !stdioPyPkgRe.MatchString(w) {
				return stdioBad("附加包名 %q 不合法", w)
			}
		}
		if s.Python != "" && !stdioPyVerRe.MatchString(s.Python) {
			return stdioBad("Python 版本 %q 不合法", s.Python)
		}
	case StdioKindPython:
		if !stdioModuleRe.MatchString(s.Module) {
			return stdioBad("模块名 %q 不合法", s.Module)
		}
		if !stdioPyPkgRe.MatchString(s.Package) {
			return stdioBad("Python 包名 %q 不合法", s.Package)
		}
	case StdioKindNode:
		if len(s.Args) == 0 || !path.IsAbs(s.Args[0]) {
			return stdioBad("node 后面需要写脚本路径")
		}
	case StdioKindCommand:
	default:
		return stdioBad("不认识的命令类型 %q", s.Kind)
	}
	if len(s.Offline) > 0 {
		if s.Kind == StdioKindNode || s.Kind == StdioKindCommand {
			return stdioBad("这种命令不需要安装，不用提供离线安装包")
		}
		if len(s.Offline) > maxStdioOffline {
			return stdioBad("离线安装包最多 %d 个", maxStdioOffline)
		}
		for _, f := range s.Offline {
			if err := checkStdioOfflineFile(s.Kind, f); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkStdioOfflineFile(kind, f string) error {
	c := path.Clean(f)
	if f == "" || c != f || path.IsAbs(f) || c == "." || c == ".." || strings.HasPrefix(c, "../") || strings.ContainsAny(f, "\x00\n") {
		return stdioBad("离线安装包 %q 需要写工作区里的相对路径，例如 uploads/xxx.tgz", f)
	}
	low := strings.ToLower(f)
	ok := false
	switch kind {
	case StdioKindNPM:
		ok = strings.HasSuffix(low, ".tgz") || strings.HasSuffix(low, ".tar.gz")
	default:
		ok = strings.HasSuffix(low, ".whl") || strings.HasSuffix(low, ".tar.gz") || strings.HasSuffix(low, ".zip")
	}
	if !ok {
		if kind == StdioKindNPM {
			return stdioBad("离线安装包 %q 应该是 npm pack 打出的 .tgz 文件", f)
		}
		return stdioBad("离线安装包 %q 应该是 Python 的 .whl 或源码包（.tar.gz）", f)
	}
	return nil
}

// checkStdioEnv 校验环境变量：名称合法、不以 ZEOKEEL_ 开头（平台保留）、最多 30 个、每个值最多 4096 字符。
func checkStdioEnv(env map[string]string) error {
	if len(env) > maxStdioEnv {
		return stdioBad("环境变量最多 %d 个", maxStdioEnv)
	}
	for k, v := range env {
		if !stdioEnvNameRe.MatchString(k) {
			return stdioBad("环境变量名 %q 不合法：只能用字母、数字、下划线，且不能以数字开头", k)
		}
		if strings.HasPrefix(strings.ToUpper(k), "ZEOKEEL_") {
			return stdioBad("环境变量 %s 是平台保留的名字，请换一个", k)
		}
		if len(v) > maxStdioEnvValue || strings.ContainsRune(v, 0) {
			return stdioBad("环境变量 %s 的值太长（最多 %d 个字符）", k, maxStdioEnvValue)
		}
	}
	return nil
}

// stdioDir 返回连接在沙箱内的安装目录。
func stdioDir(slug string) string { return path.Join(StdioWorkspace, stdioInstallRoot, slug) }

func stdioOfflinePaths(files []string) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = path.Join(StdioWorkspace, f)
	}
	return out
}

func stdioFindLinks(files []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, f := range stdioOfflinePaths(files) {
		if d := path.Dir(f); !seen[d] {
			seen[d] = true
			out = append(out, "--find-links", d)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return append([]string{"--no-index"}, out...)
}

// PlanStdio 给出安装与启动计划。slug 是连接短名（安装目录名）。
func PlanStdio(s StdioSpec, slug string) (StdioPlan, error) {
	if err := s.Validate(); err != nil {
		return StdioPlan{}, err
	}
	if !stdioBinRe.MatchString(slug) {
		return StdioPlan{}, fmt.Errorf("连接短名不合法：%q", slug)
	}
	dir := stdioDir(slug)
	p := StdioPlan{Dir: dir, WorkDir: StdioWorkspace, Env: []string{}}
	switch s.Kind {
	case StdioKindNPM:
		prefix := dir + "/npm"
		install := []string{"npm", "install", "--no-audit", "--no-fund", "--prefix", prefix}
		if len(s.Offline) > 0 {
			install = append(install, stdioOfflinePaths(s.Offline)...)
		} else {
			install = append(install, s.Package)
		}
		p.Install = []StdioStep{
			{Label: "清理旧的安装", Argv: []string{"rm", "-rf", prefix}},
			{Label: "安装 " + s.Package, Argv: install},
		}
		p.Launch = []string{"npm", "exec", "--prefix", prefix, "--offline", "--yes"}
		if s.Bin != "" {
			p.Launch = append(p.Launch, "--package", stdioNPMName(s.Package), "--", s.Bin)
		} else {
			p.Launch = append(p.Launch, "--", stdioNPMName(s.Package))
		}
		p.Env = append(p.Env, "PATH="+prefix+"/node_modules/.bin:"+stdioDefaultPath)
	case StdioKindUV:
		uv := dir + "/uv"
		env := []string{"UV_TOOL_DIR=" + uv + "/tools", "UV_TOOL_BIN_DIR=" + uv + "/bin", "UV_CACHE_DIR=" + uv + "/cache",
			"UV_PYTHON_INSTALL_DIR=" + uv + "/python", "UV_LINK_MODE=copy"}
		install := []string{"uv", "tool", "install"}
		install = append(install, stdioFindLinks(s.Offline)...)
		if s.Python != "" {
			install = append(install, "--python", s.Python)
		}
		for _, w := range s.With {
			install = append(install, "--with", w)
		}
		install = append(install, s.Package)
		p.Install = []StdioStep{
			{Label: "清理旧的安装", Argv: []string{"rm", "-rf", uv + "/tools", uv + "/bin"}},
			{Label: "安装 " + s.Package, Argv: install, Env: env},
		}
		p.Launch = []string{uv + "/bin/" + s.Bin}
	case StdioKindPython:
		venv := dir + "/venv"
		install := []string{venv + "/bin/python", "-m", "pip", "install", "--disable-pip-version-check"}
		install = append(install, stdioFindLinks(s.Offline)...)
		install = append(install, s.Package)
		p.Install = []StdioStep{
			{Label: "清理旧的安装", Argv: []string{"rm", "-rf", venv}},
			{Label: "创建 Python 环境", Argv: []string{"python3", "-m", "venv", venv}},
			// 沙箱默认 PIP_USER=1（装到工作区 .home）；虚拟环境里必须关掉，否则 pip 拒绝安装。
			{Label: "安装 " + s.Package, Argv: install, Env: []string{"PIP_USER=0"}},
		}
		p.Launch = []string{venv + "/bin/python", "-m", s.Module}
	default:
		p.Launch = []string{s.Command}
	}
	p.Launch = append(p.Launch, s.Args...)
	return p, nil
}
