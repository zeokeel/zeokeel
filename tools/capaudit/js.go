// DSH side of the capability audit: static extraction from the TypeScript
// sources at $DSH (packages/<group>/<pkg>/src/**).
//
// The scanner is deliberately literal: it tokenizes (comments dropped, strings
// decoded, regex literals skipped) and then matches a small set of shapes per
// capability face. Anything it cannot decide from the tokens is recorded as an
// unresolved item with a reason instead of being dropped — the report prints
// those and counts them, because "silently zero" would be indistinguishable
// from "the package has no such capability".
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

type tokKind int

const (
	tkIdent tokKind = iota
	tkString
	tkNumber
	tkPunct
)

type jsToken struct {
	kind tokKind
	text string
	line int
}

// tokenize splits JavaScript/TypeScript source into the tokens the extractors
// need. Comments and whitespace are dropped, string literals are decoded and
// template literals are kept as one string token (their substitutions are not
// interpreted, which is enough for every capability name this tool reads).
func tokenize(src []byte) ([]jsToken, error) {
	var toks []jsToken
	line := 1
	// prevValue reports whether the previous significant token can end an
	// expression; a `/` after it divides, otherwise it starts a regex literal.
	prevValue := false
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == '\n':
			line++
			i++
		case c == ' ' || c == '\t' || c == '\r' || c == '\v' || c == '\f':
			i++
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			i += 2
			for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
				if src[i] == '\n' {
					line++
				}
				i++
			}
			i += 2
		case c == '\'' || c == '"' || c == '`':
			s, next, newlines, err := scanJSString(src, i)
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", line, err)
			}
			toks = append(toks, jsToken{kind: tkString, text: s, line: line})
			line += newlines
			i = next
			prevValue = true
		case c == '/' && !prevValue:
			// Regex literal: skip to the closing unescaped `/`, honouring
			// character classes. Flags are skipped as an identifier.
			i++
			inClass := false
			for i < len(src) {
				if src[i] == '\\' {
					i += 2
					continue
				}
				if src[i] == '\n' {
					line++
				}
				if src[i] == '[' {
					inClass = true
				} else if src[i] == ']' {
					inClass = false
				} else if src[i] == '/' && !inClass {
					i++
					break
				}
				i++
			}
			toks = append(toks, jsToken{kind: tkPunct, text: "/regex/", line: line})
			prevValue = true
		case c == '_' || c == '$' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= utf8.RuneSelf:
			start := i
			for i < len(src) && isJSIdentByte(src[i]) {
				i++
			}
			toks = append(toks, jsToken{kind: tkIdent, text: string(src[start:i]), line: line})
			prevValue = true
		case c >= '0' && c <= '9':
			start := i
			for i < len(src) && (isJSIdentByte(src[i]) || src[i] == '.') {
				i++
			}
			toks = append(toks, jsToken{kind: tkNumber, text: string(src[start:i]), line: line})
			prevValue = true
		default:
			toks = append(toks, jsToken{kind: tkPunct, text: string(c), line: line})
			prevValue = c == ')' || c == ']' || c == '}'
			i++
		}
	}
	return toks, nil
}

func isJSIdentByte(c byte) bool {
	return c == '_' || c == '$' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c >= utf8.RuneSelf
}

// scanJSString reads a '…', "…" or `…` literal starting at src[i].
func scanJSString(src []byte, i int) (string, int, int, error) {
	quote := src[i]
	i++
	var b strings.Builder
	newlines := 0
	for i < len(src) {
		c := src[i]
		if c == '\\' && i+1 < len(src) {
			n := src[i+1]
			switch n {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case '0':
				b.WriteByte(0)
			case '\n':
				newlines++
			default:
				b.WriteByte(n)
			}
			i += 2
			continue
		}
		if c == quote {
			i++
			return b.String(), i, newlines, nil
		}
		if c == '\n' {
			if quote != '`' {
				return "", 0, 0, fmt.Errorf("unterminated string literal")
			}
			newlines++
		}
		b.WriteByte(c)
		i++
	}
	if quote == '`' {
		return b.String(), i, newlines, nil
	}
	return "", 0, 0, fmt.Errorf("unterminated string literal")
}

// findMatch returns the index of the bracket that closes toks[open], or -1.
func findMatch(toks []jsToken, open int) int {
	if open >= len(toks) || !toks[open].punctOne() {
		return -1
	}
	want := toks[open].text
	var close string
	switch want {
	case "(":
		close = ")"
	case "{":
		close = "}"
	case "[":
		close = "]"
	default:
		return -1
	}
	depth := 0
	for i := open; i < len(toks); i++ {
		if !toks[i].punctOne() {
			continue
		}
		switch toks[i].text {
		case want:
			depth++
		case close:
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func (t jsToken) punctOne() bool { return t.kind == tkPunct && len(t.text) == 1 }

// objectKeys returns the keys declared directly in the object literal that
// starts at toks[open] == "{", with the string name and line for keys whose
// value is a literal (kept in keyLine), and a flag telling whether every
// key had a literal value.
func objectKeys(toks []jsToken, open int) (keys []string, lines []int) {
	end := findMatch(toks, open)
	if end < 0 {
		return nil, nil
	}
	depth := 0
	for i := open; i < end; i++ {
		t := toks[i]
		if t.punctOne() {
			switch t.text {
			case "{", "(", "[":
				depth++
			case "}", ")", "]":
				depth--
			}
			continue
		}
		if depth != 1 {
			continue
		}
		if t.kind != tkIdent && t.kind != tkString {
			continue
		}
		// A key is `name:` at depth 1. Shorthand members (`{ name }`) are
		// skipped: their value is not a literal.
		if i+1 < end && toks[i+1].punctOne() && toks[i+1].text == ":" {
			keys = append(keys, t.text)
			lines = append(lines, t.line)
			i++
		}
	}
	return keys, lines
}

// tsCaps is what one DSH package declares, per face.
type tsCaps struct {
	Entries     map[string]cite
	Subpaths    map[string]cite
	Exports     map[string]cite
	ExportTypes map[string]cite
	Services    map[string]cite
	Events      map[string]cite
	Tools       map[string]cite
	Config      map[string]cite
	Commands    map[string]cite
	Skills      map[string]cite
	Unresolved  []unresolved
}

func newTSCaps() *tsCaps {
	return &tsCaps{
		Entries: map[string]cite{}, Subpaths: map[string]cite{}, Exports: map[string]cite{}, ExportTypes: map[string]cite{}, Services: map[string]cite{},
		Events: map[string]cite{}, Tools: map[string]cite{}, Config: map[string]cite{},
		Commands: map[string]cite{}, Skills: map[string]cite{},
	}
}

func (c *tsCaps) add(m map[string]cite, name string, f string, line int) {
	if name == "" {
		return
	}
	if _, ok := m[name]; !ok {
		m[name] = cite{File: f, Line: line}
	}
}

func (c *tsCaps) unresolved(face, where, reason string) {
	c.Unresolved = append(c.Unresolved, unresolved{Face: face, Where: where, Reason: reason})
}

// scanTSDir reads every production TypeScript file of one package. Tests and
// browser-only code (src/client/**) are out of scope by design: CONVENTIONS.md
// §3 excludes them from parity, and counting them would report browser chrome
// as a missing host capability.
func scanTSDir(pkgDir string) (*tsCaps, []string, error) {
	caps := newTSCaps()
	srcDir := filepath.Join(pkgDir, "src")
	var files []string
	err := filepath.Walk(srcDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if info.IsDir() {
			name := info.Name()
			if name == "client" || name == "tests" || name == "__snapshots__" || name == "node_modules" {
				if path != srcDir {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(path, ".ts") || strings.HasSuffix(path, ".tsx") || strings.HasSuffix(path, ".d.ts") {
			return nil
		}
		if strings.HasSuffix(path, ".spec.ts") || strings.HasSuffix(path, ".test.ts") || strings.HasSuffix(path, ".perf.ts") {
			return nil
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	sort.Strings(files)
	parsed := make(map[string][]jsToken, len(files))
	for _, path := range files {
		src, err := os.ReadFile(path)
		if err != nil {
			caps.unresolved("file", relToRepo(path), "读取失败："+err.Error())
			continue
		}
		toks, err := tokenize(src)
		if err != nil {
			caps.unresolved("file", relToRepo(path), "词法解析失败："+err.Error())
			continue
		}
		parsed[path] = toks
	}
	index := newTSIndex(pkgDir, parsed)

	for _, path := range files {
		toks := parsed[path]
		rel := relFromDSH(path)
		scanTSServices(caps, toks, rel)
		scanTSEvents(caps, toks, rel)
		scanTSTools(caps, toks, rel)
		scanTSCommands(caps, toks, rel)
		scanTSSkills(caps, toks, rel)
		if isIndexFile(pkgDir, path) {
			scanTSExports(caps, index, path, rel)
		}
		scanTSConfig(caps, toks, rel, path)
	}
	return caps, files, nil
}

// tsIndex resolves `export * from './x.js'` chains so the export face reflects
// what a consumer of the package entry point actually sees.
type tsIndex struct {
	parsed map[string][]jsToken
	pkgDir string
}

func newTSIndex(pkgDir string, parsed map[string][]jsToken) *tsIndex {
	return &tsIndex{parsed: parsed, pkgDir: pkgDir}
}

func isIndexFile(pkgDir, path string) bool {
	return filepath.Clean(path) == filepath.Join(pkgDir, "src", "index.ts")
}

// resolveImport maps a relative specifier written in file to a parsed file.
func (x *tsIndex) resolveImport(file, spec string) string {
	if !strings.HasPrefix(spec, ".") {
		return ""
	}
	base := filepath.Join(filepath.Dir(file), spec)
	base = strings.TrimSuffix(base, ".js")
	base = strings.TrimSuffix(base, ".ts")
	for _, candidate := range []string{base + ".ts", filepath.Join(base, "index.ts")} {
		if _, ok := x.parsed[candidate]; ok {
			return candidate
		}
	}
	return ""
}

func scanTSExports(caps *tsCaps, index *tsIndex, path, rel string) {
	seen := map[string]bool{}
	var walk func(file, rel string, depth int)
	walk = func(file, rel string, depth int) {
		if depth > 4 || seen[file] {
			return
		}
		seen[file] = true
		toks := index.parsed[file]
		var star []string
		for i := 0; i < len(toks); i++ {
			t := toks[i]
			if t.kind != tkIdent || t.text != "export" {
				continue
			}
			j := i + 1
			if j >= len(toks) {
				break
			}
			switch nt := toks[j]; {
			case nt.kind == tkIdent && nt.text == "default":
				caps.add(caps.Exports, "default", rel, nt.line)
			case nt.kind == tkIdent && nt.text == "type":
				// `export type X = …` or `export type { X }`: types have no
				// runtime surface, so they go to their own face.
				j++
				if j < len(toks) && toks[j].kind == tkIdent {
					caps.add(caps.ExportTypes, toks[j].text, rel, toks[j].line)
				} else if j < len(toks) && toks[j].punctOne() && toks[j].text == "{" {
					collectExportListTo(caps, caps.ExportTypes, toks, j, rel)
				}
			case nt.kind == tkIdent && (nt.text == "async" || nt.text == "abstract" || nt.text == "declare" || nt.text == "default"):
				j++
				if j < len(toks) && toks[j].kind == tkIdent {
					if isExportDeclKeyword(toks[j].text) {
						for _, name := range declaredNames(toks, j) {
							caps.add(caps.Exports, name.text, rel, name.line)
						}
					} else {
						caps.add(caps.Exports, toks[j].text, rel, toks[j].line)
					}
				}
			case nt.kind == tkIdent && isExportDeclKeyword(nt.text):
				target := caps.Exports
				if nt.text == "interface" {
					target = caps.ExportTypes
				}
				for _, name := range declaredNames(toks, j) {
					caps.add(target, name.text, rel, name.line)
				}
			case nt.punctOne() && nt.text == "{":
				collectExportList(caps, toks, j, rel)
			case nt.punctOne() && nt.text == "*":
				k := j + 1
				if k < len(toks) && toks[k].kind == tkIdent && toks[k].text == "as" && k+1 < len(toks) {
					caps.add(caps.Exports, toks[k+1].text, rel, toks[k+1].line)
					break
				}
				if k < len(toks) && toks[k].kind == tkIdent && toks[k].text == "from" && k+1 < len(toks) && toks[k+1].kind == tkString {
					star = append(star, toks[k+1].text)
				}
			}
		}
		for _, spec := range star {
			if target := index.resolveImport(file, spec); target != "" {
				walk(target, relFromDSH(target), depth+1)
			} else {
				caps.unresolved("export", rel, "`export * from '"+spec+"'` 无法解析（非相对路径或文件不存在）")
			}
		}
	}
	walk(path, rel, 0)
}

func isExportDeclKeyword(s string) bool {
	switch s {
	case "const", "let", "var", "function", "class", "interface", "enum":
		return true
	}
	return false
}

func isJSKeyword(s string) bool {
	switch s {
	case "const", "let", "var", "function", "class", "interface", "type", "enum", "async", "default", "from", "as", "export":
		return true
	}
	return false
}

// collectExportList reads `{ a, b as c, type d }` starting at toks[open].
func collectExportList(caps *tsCaps, toks []jsToken, open int, rel string) {
	collectExportListTo(caps, caps.Exports, toks, open, rel)
}

// collectExportListTo reads `{ a, b as c, type d }` into the given face.
func collectExportListTo(caps *tsCaps, target map[string]cite, toks []jsToken, open int, rel string) {
	end := findMatch(toks, open)
	if end < 0 {
		return
	}
	for i := open + 1; i < end; i++ {
		t := toks[i]
		if t.kind != tkIdent || isJSKeyword(t.text) {
			continue
		}
		// Skip the local name of `a as b`: the exported name is b.
		if i+1 < end && toks[i+1].kind == tkIdent && toks[i+1].text == "as" && i+2 < end && toks[i+2].kind == tkIdent {
			caps.add(target, toks[i+2].text, rel, toks[i+2].line)
			i += 2
			continue
		}
		caps.add(target, t.text, rel, t.line)
	}
}

// scanTSServices reads `interface Context { … }` members plus explicit
// `ctx.provide('x', …)` / `ctx.set('x', …)` calls. A `.set('…')` on anything
// other than a Cordis context (HTTP headers, Electron sessions, maps) is not a
// service and is ignored rather than reported as one.
func scanTSServices(caps *tsCaps, toks []jsToken, rel string) {
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.kind == tkIdent && t.text == "interface" && i+2 < len(toks) && toks[i+1].kind == tkIdent && toks[i+1].text == "Context" && toks[i+2].punctOne() && toks[i+2].text == "{" {
			keys, lines := contextMembers(toks, i+2)
			for k, name := range keys {
				caps.add(caps.Services, name, rel, lines[k])
			}
			continue
		}
		if t.kind != tkIdent || (t.text != "provide" && t.text != "set") {
			continue
		}
		if i+2 >= len(toks) || !toks[i+1].punctOne() || toks[i+1].text != "(" {
			continue
		}
		if !receiverIsCtx(toks, i) {
			continue
		}
		if toks[i+2].kind == tkString {
			caps.add(caps.Services, toks[i+2].text, rel, toks[i+2].line)
		} else {
			caps.unresolved("service", rel+":"+itoa(t.line), "`ctx."+t.text+"` 的键不是字面量")
		}
	}
}

// receiverIsCtx reports whether the call at toks[idx] is made on a Cordis
// context (`ctx.provide(…)`, `this.ctx.on(…)`).
func receiverIsCtx(toks []jsToken, idx int) bool {
	if idx < 2 || !toks[idx-1].punctOne() || toks[idx-1].text != "." {
		return false
	}
	recv := toks[idx-2]
	if recv.kind != tkIdent {
		return false
	}
	return recv.text == "ctx" || strings.HasSuffix(recv.text, "Ctx")
}

// contextMembers returns the members of an `interface Context { … }` body that
// look like service declarations (`name: Type` or `name?: Type`).
func contextMembers(toks []jsToken, open int) ([]string, []int) {
	end := findMatch(toks, open)
	if end < 0 {
		return nil, nil
	}
	var names []string
	var lines []int
	depth := 0
	for i := open; i < end; i++ {
		t := toks[i]
		if t.punctOne() {
			switch t.text {
			case "{", "(", "[":
				depth++
			case "}", ")", "]":
				depth--
			}
			continue
		}
		if depth != 1 || t.kind != tkIdent {
			continue
		}
		j := i + 1
		if j < end && toks[j].punctOne() && toks[j].text == "?" {
			j++
		}
		if j < end && toks[j].punctOne() && toks[j].text == ":" {
			names = append(names, t.text)
			lines = append(lines, t.line)
			i = j
		}
	}
	return names, lines
}

// scanTSEvents reads `.emit('x'`, `.on('x'`, `.waterfall('x'` calls made on a
// Cordis context, plus namespaced (`ns/event`) names from any receiver. Node
// stream/emitter names such as `'data'` or `'close'` are not Cordis events and
// would otherwise flood the Go/DSH comparison with browser and process noise.
func scanTSEvents(caps *tsCaps, toks []jsToken, rel string) {
	for i := 1; i+2 < len(toks); i++ {
		t := toks[i]
		if t.kind != tkIdent {
			continue
		}
		switch t.text {
		case "emit", "on", "waterfall", "bail":
		default:
			continue
		}
		if i < 1 || !toks[i-1].punctOne() || toks[i-1].text != "." {
			continue
		}
		if !toks[i+1].punctOne() || toks[i+1].text != "(" {
			continue
		}
		isCtx := receiverIsCtx(toks, i)
		if toks[i+2].kind == tkString {
			name := toks[i+2].text
			if isCtx || strings.Contains(name, "/") {
				caps.add(caps.Events, name, rel, toks[i+2].line)
			}
		} else if isCtx && t.text != "on" {
			caps.unresolved("event", rel+":"+itoa(t.line), "`."+t.text+"` 的事件名不是字面量")
		}
	}
}

// scanTSTools reads `defineTool({ name: 'x', … })` and inline
// `ctx.tools.register({ name: 'x', … })` registrations. Non-literal names are
// reported as unresolved rather than guessed.
func scanTSTools(caps *tsCaps, toks []jsToken, rel string) {
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.kind != tkIdent {
			continue
		}
		if t.text == "defineTool" && i+2 < len(toks) && toks[i+1].punctOne() && toks[i+1].text == "(" && toks[i+2].punctOne() && toks[i+2].text == "{" {
			if name, line, ok := literalMember(toks, i+2, "name"); ok {
				caps.add(caps.Tools, name, rel, line)
			} else {
				caps.unresolved("tool", rel+":"+itoa(t.line), "defineTool 的 name 不是字面量")
			}
			continue
		}
		// `.register(` directly after `.tools`.
		if t.text == "register" && i >= 2 && toks[i-1].punctOne() && toks[i-1].text == "." &&
			toks[i-2].kind == tkIdent && toks[i-2].text == "tools" &&
			i+2 < len(toks) && toks[i+1].punctOne() && toks[i+1].text == "(" {
			arg := i + 2
			if toks[arg].punctOne() && toks[arg].text == "{" {
				if name, line, ok := literalMember(toks, arg, "name"); ok {
					caps.add(caps.Tools, name, rel, line)
				} else {
					caps.unresolved("tool", rel+":"+itoa(t.line), "ctx.tools.register 的对象字面量没有字面量 name")
				}
			} else if toks[arg].kind == tkIdent && arg+3 < len(toks) && toks[arg+1].punctOne() && toks[arg+1].text == "(" && toks[arg+2].kind == tkString {
				// `tool('read')` helper.
				caps.add(caps.Tools, toks[arg+2].text, rel, toks[arg+2].line)
			} else if toks[arg].kind == tkIdent && toks[arg].text == "defineTool" {
				// `register(defineTool({…}))`: the defineTool branch below
				// reads the name (and reports it, if it cannot).
			} else {
				caps.unresolved("tool", rel+":"+itoa(t.line), "ctx.tools.register 的实参不是对象/字符串字面量")
			}
		}
	}
}

// literalMember returns the string value of member `key` declared directly in
// the object literal at toks[open].
func literalMember(toks []jsToken, open int, key string) (string, int, bool) {
	end := findMatch(toks, open)
	if end < 0 {
		return "", 0, false
	}
	depth := 0
	for i := open; i < end; i++ {
		t := toks[i]
		if t.punctOne() {
			switch t.text {
			case "{", "(", "[":
				depth++
			case "}", ")", "]":
				depth--
			}
			continue
		}
		if depth != 1 || t.kind != tkIdent || t.text != key {
			continue
		}
		if i+2 < end && toks[i+1].punctOne() && toks[i+1].text == ":" && toks[i+2].kind == tkString {
			return toks[i+2].text, toks[i+2].line, true
		}
	}
	return "", 0, false
}

// scanTSCommands reads `ctx.commands.register({ name: 'x', … })`.
func scanTSCommands(caps *tsCaps, toks []jsToken, rel string) {
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.kind != tkIdent || t.text != "register" {
			continue
		}
		if i < 2 || !toks[i-1].punctOne() || toks[i-1].text != "." || toks[i-2].kind != tkIdent || toks[i-2].text != "commands" {
			continue
		}
		if i+2 >= len(toks) || !toks[i+1].punctOne() || toks[i+1].text != "(" {
			continue
		}
		arg := i + 2
		if toks[arg].punctOne() && toks[arg].text == "{" {
			if name, line, ok := literalMember(toks, arg, "name"); ok {
				caps.add(caps.Commands, name, rel, line)
			} else {
				caps.unresolved("command", rel+":"+itoa(t.line), "commands.register 的对象字面量没有字面量 name")
			}
		} else {
			caps.unresolved("command", rel+":"+itoa(t.line), "commands.register 的实参不是对象字面量")
		}
	}
}

// scanTSSkills reads skill names for packages that register a skill provider.
// A skill candidate is the object literal carrying `name` together with
// `description`/`invocation`/`locator`/`source`; a provider object only has
// `name`+`list`+`get`, so it is not mistaken for a skill. Providers that build
// candidates at runtime are reported as unresolved with the reason.
func scanTSSkills(caps *tsCaps, toks []jsToken, rel string) {
	registers := false
	for i := 0; i < len(toks); i++ {
		if toks[i].kind == tkIdent && toks[i].text == "registerProvider" {
			registers = true
			break
		}
	}
	if !registers {
		return
	}
	found := false
	for i := 0; i < len(toks); i++ {
		if !(toks[i].kind == tkIdent && toks[i].text == "name" && i+2 < len(toks) && toks[i+1].punctOne() && toks[i+1].text == ":" && toks[i+2].kind == tkString) {
			continue
		}
		// Walk back to the `{` that opens this object literal (same nesting).
		open := enclosingObject(toks, i)
		if open < 0 {
			continue
		}
		keys, _ := objectKeys(toks, open)
		if !hasAnyKey(keys, "description", "invocation", "locator", "source", "content", "path") {
			continue
		}
		caps.add(caps.Skills, toks[i+2].text, rel, toks[i+2].line)
		found = true
	}
	if !found {
		caps.unresolved("skill", rel, "注册了 skill provider，但技能名由运行时构造/从磁盘载入")
	}
}

// enclosingObject returns the index of the `{` that opens the object literal
// containing toks[idx], or -1.
func enclosingObject(toks []jsToken, idx int) int {
	depth := 0
	for i := idx - 1; i >= 0; i-- {
		if !toks[i].punctOne() {
			continue
		}
		switch toks[i].text {
		case "}":
			depth++
		case "{":
			if depth == 0 {
				return i
			}
			depth--
		}
	}
	return -1
}

func hasAnyKey(keys []string, want ...string) bool {
	for _, k := range keys {
		for _, w := range want {
			if k == w {
				return true
			}
		}
	}
	return false
}

// scanTSConfig reads the top-level fields of `export const Config = <schema>`.
func scanTSConfig(caps *tsCaps, toks []jsToken, rel, path string) {
	for i := 0; i+2 < len(toks); i++ {
		if !(toks[i].kind == tkIdent && toks[i].text == "export" &&
			toks[i+1].kind == tkIdent && toks[i+1].text == "const" &&
			toks[i+2].kind == tkIdent && toks[i+2].text == "Config") {
			continue
		}
		// Find the assignment, then the first `{` that opens the schema body.
		j := i + 3
		for j < len(toks) && !(toks[j].punctOne() && toks[j].text == "=") {
			if toks[j].punctOne() && toks[j].text == ";" {
				break
			}
			j++
		}
		if j >= len(toks) {
			continue
		}
		obj := -1
		for k := j + 1; k < len(toks); k++ {
			if toks[k].punctOne() && toks[k].text == ";" {
				break
			}
			if toks[k].kind == tkIdent && (toks[k].text == "object" || toks[k].text == "intersect" || toks[k].text == "pick") {
				for m := k + 1; m < len(toks); m++ {
					if toks[m].punctOne() && toks[m].text == "(" {
						continue
					}
					if toks[m].punctOne() && toks[m].text == "{" {
						obj = m
					}
					break
				}
				break
			}
			if toks[k].punctOne() && toks[k].text == "{" {
				obj = k
				break
			}
		}
		if obj < 0 {
			caps.unresolved("config", rel+":"+itoa(toks[i].line), "Config 不是内联 schema 对象（可能引用别处的字段表）")
			continue
		}
		keys, lines := objectKeys(toks, obj)
		if objHasSpread(toks, obj) {
			caps.unresolved("config", rel+":"+itoa(toks[i].line), "Config 的 schema 对象含展开（…变量），展开进来的字段无法静态列出")
		}
		for k, name := range keys {
			caps.add(caps.Config, name, rel, lines[k])
		}
		return
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// declaredNames reads the names declared by the declaration keyword at
// toks[kw] (`function f`, `class C`, `interface I`, `enum E`, `const a = 1, b = 2`).
func declaredNames(toks []jsToken, kw int) []jsToken {
	if kw >= len(toks) {
		return nil
	}
	switch toks[kw].text {
	case "function", "class", "interface", "enum":
		if kw+1 < len(toks) && toks[kw+1].kind == tkIdent {
			return []jsToken{toks[kw+1]}
		}
		return nil
	case "const", "let", "var":
	default:
		return nil
	}
	var out []jsToken
	i := kw + 1
	for i < len(toks) && len(out) < 32 {
		if toks[i].kind != tkIdent || isJSKeyword(toks[i].text) {
			break
		}
		out = append(out, toks[i])
		// Skip the initializer up to the next top-level `,` of this statement.
		depth := 0
		i++
		comma := false
		for i < len(toks) {
			t := toks[i]
			if t.punctOne() {
				switch t.text {
				case "{", "(", "[":
					depth++
				case "}", ")", "]":
					depth--
					if depth < 0 {
						return out
					}
				case ",":
					if depth == 0 {
						comma = true
					}
				case ";":
					if depth == 0 {
						return out
					}
				}
				if comma {
					i++
					comma = false
					break
				}
			}
			i++
		}
	}
	return out
}

// objHasSpread reports whether the object literal at toks[open] contains a
// `...expr` spread directly inside it.
func objHasSpread(toks []jsToken, open int) bool {
	end := findMatch(toks, open)
	if end < 0 {
		return false
	}
	depth := 0
	for i := open; i < end; i++ {
		t := toks[i]
		if !t.punctOne() {
			continue
		}
		switch t.text {
		case "{", "(", "[":
			depth++
		case "}", ")", "]":
			depth--
		case ".":
			if depth == 1 && i+2 < end && toks[i+1].punctOne() && toks[i+1].text == "." && toks[i+2].punctOne() && toks[i+2].text == "." {
				return true
			}
		}
	}
	return false
}
