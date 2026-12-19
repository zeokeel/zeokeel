package platform

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// 本地只读命令识别（走查 U4，ADR-364）。
//
// 任务读过外部内容后（ADR-241/242），执行命令前要先问员工；但查看文件、查版本、检查 Python 包能否导入这类
// 本地只读命令既不联网、也不改任何文件，询问只制造打扰（试用环境实测：一次 pip 失败后连
// `python3 -c "import docx"` 都要员工点允许）。这里用**保守白名单**识别这类命令：
//   - 只接受简单命令经 `&&`、`||`、`;`、`|` 串联；任何输出重定向（`2>&1`、`>/dev/null` 除外）、
//     命令替换（`$(…)`、反引号）、进程替换、后台 `&`、前置变量赋值、here-doc 一律不算只读；
//   - 每个简单命令的程序必须在只读清单内，且没有会写文件 / 执行其他程序的参数（如 find -delete/-exec、sort -o、rg --pre）；
//   - `python3 -c` 只接受 import 语句与打印模块属性（如 `import docx; print(docx.__version__)`）；
//   - 版本查询（`pandoc --version`）与 `pip list/show/freeze` 视为只读。
// 识别不了的一律按"不是只读"处理，仍走命令审批——宁可多问一次，也不误放。
// 不含 git：仓库自带的配置（core.fsmonitor、diff.external 等）可以让 `git status` 执行任意程序。

// agentReadOnlyPrograms 是参数不会导致写文件或执行其他程序的只读程序（个别程序的危险参数在 agentReadOnlyArgsOK 中排除）。
// bounded: 只读常量表，初始化后不再写入。
var agentReadOnlyPrograms = map[string]bool{
	"ls": true, "cat": true, "head": true, "tail": true, "wc": true, "grep": true, "egrep": true, "fgrep": true,
	"rg": true, "file": true, "stat": true, "du": true, "df": true, "pwd": true, "echo": true, "printf": true,
	"which": true, "type": true, "whoami": true, "id": true, "date": true, "uname": true, "cut": true, "tr": true,
	"nl": true, "md5sum": true, "sha1sum": true, "sha256sum": true, "tree": true, "realpath": true, "readlink": true,
	"basename": true, "dirname": true, "diff": true, "cmp": true, "column": true, "jq": true, "pdfinfo": true,
	"free": true, "nproc": true, "ps": true, "true": true, "false": true, "test": true, "[": true, "fc-list": true,
	"locale": true, "printenv": true, "sort": true, "uniq": true, "find": true, "cd": true,
}

// agentVersionPrograms 是只带版本参数时视为只读的程序（必须是裸命令名，不接受 ./xxx 这类工作区脚本）。
// bounded: 只读常量表，初始化后不再写入。
var agentVersionPrograms = map[string]bool{
	"python": true, "python3": true, "node": true, "npm": true, "npx": true, "pip": true, "pip3": true,
	"pandoc": true, "git": true, "rg": true, "jq": true, "sqlite3": true, "curl": true, "wget": true, "bash": true,
	"sh": true, "go": true, "java": true, "gcc": true, "perl": true, "tar": true, "zip": true, "unzip": true,
	"pdftotext": true, "pdfinfo": true,
}

var (
	agentPyImportRe = regexp.MustCompile(`^import\s+[\w.]+(\s+as\s+\w+)?(\s*,\s*[\w.]+(\s+as\s+\w+)?)*$`)
	agentPyFromRe   = regexp.MustCompile(`^from\s+[\w.]+\s+import\s+(\*|\(?\s*\w+(\s+as\s+\w+)?(\s*,\s*\w+(\s+as\s+\w+)?)*\s*\)?)$`)
	agentPyPrintRe  = regexp.MustCompile(`^print\(\s*[\w.]+(\s*,\s*[\w.]+)*\s*\)$`)
)

// agentCommandLocalReadOnly 报告命令是否为本地只读命令（不联网、不写文件、不执行工作区里的程序）。
func agentCommandLocalReadOnly(cmd string) bool {
	cmds, ok := agentSplitSimpleCommands(cmd)
	if !ok || len(cmds) == 0 {
		return false
	}
	for _, words := range cmds {
		if len(words) == 0 || !agentReadOnlySimpleCommand(words) {
			return false
		}
	}
	return true
}

func agentReadOnlySimpleCommand(words []string) bool {
	prog := words[0]
	args := words[1:]
	if strings.Contains(prog, "=") {
		return false // 前置变量赋值（FOO=1 cmd）
	}
	bare := !strings.Contains(prog, "/")
	name := path.Base(prog)
	if bare && agentVersionPrograms[name] && len(args) == 1 && slices.Contains([]string{"--version", "-V", "-v", "version"}, args[0]) {
		return true
	}
	switch name {
	case "python", "python3":
		return bare && agentPythonReadOnly(args)
	case "pip", "pip3":
		return bare && agentPipReadOnly(args)
	}
	if !agentReadOnlyPrograms[name] {
		return false
	}
	// 只读程序也只接受系统路径（/usr/bin/ls）或裸命令名，不接受工作区里同名的脚本（./ls）。
	if !bare && !strings.HasPrefix(prog, "/usr/bin/") && !strings.HasPrefix(prog, "/bin/") {
		return false
	}
	return agentReadOnlyArgsOK(name, args)
}

// agentReadOnlyArgsOK 排除只读程序里会写文件或执行其他程序的参数。
func agentReadOnlyArgsOK(name string, args []string) bool {
	switch name {
	case "find":
		for _, a := range args {
			switch a {
			case "-exec", "-execdir", "-ok", "-okdir", "-delete", "-fprint", "-fprint0", "-fprintf", "-fls":
				return false
			}
		}
	case "sort":
		for _, a := range args {
			if a == "-o" || strings.HasPrefix(a, "--output") || (strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.Contains(a, "o")) {
				return false
			}
		}
	case "uniq":
		pos := 0
		for _, a := range args {
			if !strings.HasPrefix(a, "-") {
				pos++
			}
		}
		return pos <= 1 // 第二个位置参数是输出文件
	case "rg":
		for _, a := range args {
			if strings.HasPrefix(a, "--pre") {
				return false
			}
		}
	case "tree":
		for _, a := range args {
			if a == "-o" {
				return false
			}
		}
	case "date":
		for _, a := range args {
			if a == "-s" || strings.HasPrefix(a, "--set") {
				return false
			}
		}
	case "file":
		for _, a := range args {
			if a == "-C" || a == "--compile" {
				return false
			}
		}
	}
	return true
}

// agentPythonReadOnly：python3 -c "<只有 import 与打印模块属性>"、python3 -m pip list/show/freeze。
func agentPythonReadOnly(args []string) bool {
	if len(args) == 2 && args[0] == "-c" {
		return agentPythonImportOnly(args[1])
	}
	if len(args) >= 3 && args[0] == "-m" && args[1] == "pip" {
		return agentPipReadOnly(args[2:])
	}
	return false
}

func agentPipReadOnly(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "list", "show", "freeze", "--version", "-V":
		for _, a := range args[1:] {
			if a == "--path" || strings.HasPrefix(a, "--log") {
				return false
			}
		}
		return true
	}
	return false
}

func agentPythonImportOnly(code string) bool {
	stmts := strings.FieldsFunc(code, func(r rune) bool { return r == ';' || r == '\n' })
	n := 0
	for _, st := range stmts {
		st = strings.TrimSpace(st)
		if st == "" {
			continue
		}
		n++
		if st == "pass" || agentPyImportRe.MatchString(st) || agentPyFromRe.MatchString(st) || agentPyPrintRe.MatchString(st) {
			continue
		}
		return false
	}
	return n > 0
}

// agentSplitSimpleCommands 用最小的 shell 词法把命令拆成简单命令（按 && || ; | 换行分隔），并展开引号。
// 遇到无法确定安全的构造（重定向、命令替换、进程替换、后台、here-doc、未闭合引号）返回 ok=false。
func agentSplitSimpleCommands(cmd string) (cmds [][]string, ok bool) {
	var (
		words []string
		cur   strings.Builder
		inW   bool
	)
	endWord := func() {
		if inW {
			words = append(words, cur.String())
			cur.Reset()
			inW = false
		}
	}
	endCmd := func() {
		endWord()
		if len(words) > 0 {
			cmds = append(cmds, words)
		}
		words = nil
	}
	rs := []rune(cmd)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case c == '\'':
			j := i + 1
			for j < len(rs) && rs[j] != '\'' {
				j++
			}
			if j >= len(rs) {
				return nil, false
			}
			cur.WriteString(string(rs[i+1 : j]))
			inW = true
			i = j
		case c == '"':
			j := i + 1
			for ; j < len(rs) && rs[j] != '"'; j++ {
				switch rs[j] {
				case '\\':
					if j+1 < len(rs) {
						j++
						cur.WriteRune(rs[j])
					}
					continue
				case '`':
					return nil, false
				case '$':
					if j+1 < len(rs) && rs[j+1] == '(' {
						return nil, false
					}
				}
				cur.WriteRune(rs[j])
			}
			if j >= len(rs) {
				return nil, false
			}
			inW = true
			i = j
		case c == '\\':
			if i+1 < len(rs) {
				i++
				if rs[i] != '\n' {
					cur.WriteRune(rs[i])
					inW = true
				}
			}
		case c == '`':
			return nil, false
		case c == '$' && i+1 < len(rs) && rs[i+1] == '(':
			return nil, false
		case c == ';' || c == '\n':
			endCmd()
		case c == '|':
			if i+1 < len(rs) && rs[i+1] == '|' {
				i++
			}
			endCmd()
		case c == '&':
			if i+1 < len(rs) && rs[i+1] == '&' {
				i++
				endCmd()
				continue
			}
			if i+1 < len(rs) && rs[i+1] == '>' { // &>/dev/null
				n, good := agentDevNullRedirect(rs, i+2)
				if !good {
					return nil, false
				}
				endWord()
				i = n - 1
				continue
			}
			return nil, false // 后台执行
		case c == '>':
			// 只接受 2>&1、>/dev/null、2>/dev/null（之前的 fd 数字已在当前词里，丢弃）。
			fd := cur.String()
			if inW && fd != "1" && fd != "2" {
				return nil, false
			}
			cur.Reset()
			inW = false
			if i+2 < len(rs) && rs[i+1] == '&' && (rs[i+2] == '1' || rs[i+2] == '2') {
				i += 2
				continue
			}
			n, good := agentDevNullRedirect(rs, i+1)
			if !good {
				return nil, false
			}
			i = n - 1
		case c == '<' || c == '(' || c == ')' || c == '{' || c == '}':
			return nil, false
		case c == ' ' || c == '\t':
			endWord()
		default:
			cur.WriteRune(c)
			inW = true
		}
	}
	endCmd()
	return cmds, true
}

// agentDevNullRedirect 检查 rs[i:] 是否为（可选空白 +）/dev/null 且其后是分隔符；返回 /dev/null 之后的位置。
func agentDevNullRedirect(rs []rune, i int) (int, bool) {
	for i < len(rs) && (rs[i] == ' ' || rs[i] == '\t') {
		i++
	}
	const target = "/dev/null"
	if !strings.HasPrefix(string(rs[i:]), target) {
		return 0, false
	}
	n := i + len([]rune(target))
	if n < len(rs) && !strings.ContainsRune(" \t;|&\n", rs[n]) {
		return 0, false
	}
	return n, true
}
