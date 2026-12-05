// Go-only replacement for `evaluate()` in vendor/loader/src/config/utils.ts.
//
// DSH evaluates `!!js` scalars with `new Function('ctx', 'expr', 'with (ctx) { return eval(expr) }')`.
// Go has no JavaScript engine, so this file implements a small expression
// interpreter whose grammar covers the expressions that occur in DSH's shipped
// cordis.yml / cordis.patch.yml files and whose capability surface is a
// WHITELIST: only the identifiers, members and methods listed below exist.
// Anything else fails loudly with an *ExprError naming the expression.
//
// Grammar: literals (string, number, true/false/null/undefined), array and
// object literals, identifiers, member access (`.x`, `?.x`, `[i]`), calls,
// single-expression arrow functions, unary `!`/`-`/`+`, `===`/`!==`/`==`/`!=`,
// `<`/`>`/`<=`/`>=`, `+`/`-`, `&&`, `||`, `??`, `?:` and parentheses.
//
// Whitelisted globals (see globalIdent):
//
//	process.env.X, process.platform, process.execPath, process.cwd(),
//	process.getBuiltinModule('node:path').{join,dirname,basename,resolve}(...),
//	process.getBuiltinModule('node:module').createRequire(url).resolve(spec),
//	ctx.get(name), ctx.<service>, ctx.baseUrl, baseUrl,
//	dshHomePath(...segments), dshPath(category, ...segments)  (injected; ZeoKeel
//	  binds them to its own home, and a provided `dshHomePath`/`dshPath`
//	  service of type HostFunc wins, as `with (ctx)` resolves it in DSH),
//	Number(v), String(v), Boolean(v), JSON.parse(s), JSON.stringify(v),
//	undefined, NaN, Infinity.
//
// Whitelisted methods: string split/trim/replace/includes/startsWith/endsWith/
// toLowerCase/toUpperCase/length; array map/filter/includes/join/length.
package loader

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"unicode"
)

// Undefined is the JavaScript `undefined` value produced by expressions
// (e.g. an unset `process.env.X`). Interpolate drops object keys whose value
// is Undefined and turns other Undefined results into nil.
var Undefined = undefinedValue{}

type undefinedValue struct{}

func (undefinedValue) String() string { return "undefined" }

// PropertyGetter lets a Go service expose members to `!!js` expressions
// (`ctx.webStartup.port`). Maps and exported struct fields work without it.
type PropertyGetter interface {
	JSProperty(name string) (any, bool)
}

// HostFunc is a callable host value exposed to `!!js` expressions. DSH provides
// some context services as plain JavaScript functions — `ctx.provide('dshHomePath',
// dshHomePath)` is one — and `with (ctx)` makes them callable names. A service
// provided under this type is called with the expression's evaluated arguments;
// its error reaches the caller as the expression's error.
//
//	ctx.Provide(appboot.DshHomePathKey,
//	    loader.HostFunc(func(args []any) (any, error) { … }))
type HostFunc func(args []any) (any, error)

// JSApply calls f with the expression's arguments.
func (f HostFunc) JSApply(args []any) (any, error) { return f(args) }

// Env is the injectable evaluation environment of `!!js` expressions.
// Every field is optional; DefaultEnv fills the process-backed defaults.
type Env struct {
	// LookupEnv backs `process.env.X`.
	LookupEnv func(key string) (string, bool)
	// Cwd backs `process.cwd()` and relative `path.resolve`.
	Cwd func() (string, error)
	// Platform backs `process.platform` (Node spelling: linux, darwin, win32).
	Platform string
	// ExecPath backs `process.execPath`.
	ExecPath func() (string, error)
	// HomePath backs `dshHomePath(...segments)`. DSH binds DSH_HOME/~/.dsh;
	// ZeoKeel injects ZEOKEEL_HOME/~/.zeokeel. Nil makes the call fail. A
	// `dshHomePath` service in Service wins over this hook, as in DSH where
	// `with (ctx)` resolves the name to the service.
	HomePath func(segments ...string) (string, error)
	// CategoryPath backs `dshPath(category, ...segments)`, the category
	// directory under the home (`config`, `data`, `state`, `cache`, `backup`).
	// Its first argument is the category, or DSH's `{category, dshHome}`
	// location object. Nil makes the call fail; a `dshPath` service wins.
	CategoryPath func(category string, segments ...string) (string, error)
	// BaseURL backs `baseUrl` and `ctx.baseUrl` (a file:// URL of the config directory).
	BaseURL string
	// Resolve backs `createRequire(parent).resolve(specifier)`. Nil makes the call fail.
	Resolve func(specifier, parent string) (string, error)
	// Service backs `ctx.get(name)` and `ctx.<name>`; a miss is `undefined`.
	Service func(name string) (any, bool)
}

// NodePlatform maps a Go GOOS to Node's `process.platform`.
func NodePlatform(goos string) string {
	if goos == "windows" {
		return "win32"
	}
	return goos
}

// DefaultEnv returns the process-backed environment. Resolve finds the
// packages registered with RegisterPackageRoot; HomePath, CategoryPath and
// Service stay nil: they are host decisions.
func DefaultEnv() Env {
	return Env{
		LookupEnv: os.LookupEnv,
		Cwd:       os.Getwd,
		Platform:  NodePlatform(runtime.GOOS),
		ExecPath:  os.Executable,
		Resolve:   ResolveRegisteredPackage,
	}
}

// ExprError is an expression that failed to parse or evaluate.
type ExprError struct {
	Expr string
	Err  error
}

func (e *ExprError) Error() string {
	return fmt.Sprintf("!!js expression %q: %v", e.Expr, e.Err)
}

func (e *ExprError) Unwrap() error { return e.Err }

// UnavailableError is an expression calling a host capability the
// environment does not supply (a nil Env hook): `<what> is not available`.
type UnavailableError struct {
	What string
}

func (e *UnavailableError) Error() string { return e.What + " is not available" }

// Evaluate evaluates one `!!js` expression against env.
func Evaluate(env *Env, expr string) (result any, err error) {
	if env == nil {
		d := DefaultEnv()
		env = &d
	}
	p := &parser{src: expr}
	if err := p.tokenize(); err != nil {
		return nil, &ExprError{expr, err}
	}
	n, err := p.parseExpression()
	if err == nil && p.peek().kind != tEOF {
		err = fmt.Errorf("unexpected token %q", p.peek().text)
	}
	if err != nil {
		return nil, &ExprError{expr, err}
	}
	ev := &evaluator{env: env}
	defer func() {
		if r := recover(); r != nil {
			result, err = nil, &ExprError{expr, fmt.Errorf("panic: %v", r)}
		}
	}()
	v, err := ev.eval(n, nil)
	if err != nil {
		return nil, &ExprError{expr, err}
	}
	return v, nil
}

// ---- tokenizer ----

type tokenKind int

const (
	tEOF tokenKind = iota
	tNum
	tStr
	tIdent
	tPunct
)

type token struct {
	kind tokenKind
	text string
	num  float64
}

type parser struct {
	src  string
	toks []token
	pos  int
}

var puncts = []string{"===", "!==", "...", "?.", "??", "=>", "==", "!=", "<=", ">=", "&&", "||",
	"(", ")", "[", "]", "{", "}", ",", ".", "?", ":", "!", "+", "-", "<", ">"}

func (p *parser) tokenize() error {
	s := p.src
	i := 0
	for i < len(s) {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '\'' || c == '"' || c == '`':
			j := i + 1
			var b strings.Builder
			for {
				if j >= len(s) {
					return errors.New("unterminated string literal")
				}
				if s[j] == c {
					break
				}
				if c == '`' && s[j] == '$' && j+1 < len(s) && s[j+1] == '{' {
					return errors.New("template substitutions are not supported")
				}
				if s[j] == '\\' && j+1 < len(s) {
					j++
					switch s[j] {
					case 'n':
						b.WriteByte('\n')
					case 't':
						b.WriteByte('\t')
					case 'r':
						b.WriteByte('\r')
					case '0':
						b.WriteByte(0)
					case 'u':
						if j+4 < len(s) {
							if r, err := strconv.ParseUint(s[j+1:j+5], 16, 32); err == nil {
								b.WriteRune(rune(r))
								j += 4
								break
							}
						}
						return errors.New("invalid unicode escape")
					default:
						b.WriteByte(s[j])
					}
					j++
					continue
				}
				b.WriteByte(s[j])
				j++
			}
			p.toks = append(p.toks, token{kind: tStr, text: b.String()})
			i = j + 1
		case c >= '0' && c <= '9' || c == '.' && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '9':
			j := i
			for j < len(s) && (isIdentChar(rune(s[j])) || s[j] == '.' ||
				(s[j] == '+' || s[j] == '-') && (s[j-1] == 'e' || s[j-1] == 'E') && !strings.HasPrefix(s[i:], "0x")) {
				j++
			}
			text := strings.ReplaceAll(s[i:j], "_", "")
			var f float64
			if strings.HasPrefix(text, "0x") || strings.HasPrefix(text, "0X") {
				u, err := strconv.ParseUint(text[2:], 16, 64)
				if err != nil {
					return fmt.Errorf("invalid number %q", text)
				}
				f = float64(u)
			} else {
				var err error
				f, err = strconv.ParseFloat(text, 64)
				if err != nil {
					return fmt.Errorf("invalid number %q", text)
				}
			}
			p.toks = append(p.toks, token{kind: tNum, text: text, num: f})
			i = j
		case isIdentStart(rune(c)):
			j := i
			for j < len(s) && isIdentChar(rune(s[j])) {
				j++
			}
			p.toks = append(p.toks, token{kind: tIdent, text: s[i:j]})
			i = j
		default:
			matched := false
			for _, punct := range puncts {
				if strings.HasPrefix(s[i:], punct) {
					// `?.5` is a conditional followed by a number, not optional chaining
					if punct == "?." && i+2 < len(s) && s[i+2] >= '0' && s[i+2] <= '9' {
						continue
					}
					p.toks = append(p.toks, token{kind: tPunct, text: punct})
					i += len(punct)
					matched = true
					break
				}
			}
			if !matched {
				return fmt.Errorf("unexpected character %q", string(c))
			}
		}
	}
	p.toks = append(p.toks, token{kind: tEOF})
	return nil
}

func isIdentStart(r rune) bool { return r == '_' || r == '$' || unicode.IsLetter(r) }
func isIdentChar(r rune) bool  { return isIdentStart(r) || unicode.IsDigit(r) }

// ---- parser ----

type node any

type (
	litNode    struct{ value any }
	identNode  struct{ name string }
	arrayNode  struct{ items []node }
	objectNode struct {
		keys   []string
		values []node
	}
	memberNode struct {
		object   node
		name     string // static member
		index    node   // computed member
		optional bool
	}
	callNode struct {
		callee   node
		args     []node
		optional bool
	}
	unaryNode struct {
		op      string
		operand node
	}
	binaryNode struct {
		op          string
		left, right node
	}
	condNode  struct{ test, then, otherwise node }
	arrowNode struct {
		params []string
		body   node
	}
)

func (p *parser) peek() token { return p.toks[p.pos] }
func (p *parser) next() token {
	t := p.toks[p.pos]
	if t.kind != tEOF {
		p.pos++
	}
	return t
}
func (p *parser) isPunct(text string) bool {
	t := p.peek()
	return t.kind == tPunct && t.text == text
}
func (p *parser) expect(text string) error {
	if !p.isPunct(text) {
		t := p.peek()
		if t.kind == tEOF {
			return fmt.Errorf("expected %q, got end of expression", text)
		}
		return fmt.Errorf("expected %q, got %q", text, t.text)
	}
	p.next()
	return nil
}

func (p *parser) parseExpression() (node, error) {
	if arrow, ok, err := p.tryArrow(); ok || err != nil {
		return arrow, err
	}
	return p.parseConditional()
}

func (p *parser) tryArrow() (node, bool, error) {
	start := p.pos
	t := p.peek()
	var params []string
	switch {
	case t.kind == tIdent && p.toks[start+1].kind == tPunct && p.toks[start+1].text == "=>":
		params = []string{t.text}
		p.pos += 2
	case t.kind == tPunct && t.text == "(":
		// find the matching paren, then require `=>`
		depth, j := 0, start
		for ; j < len(p.toks); j++ {
			tk := p.toks[j]
			if tk.kind == tPunct && (tk.text == "(" || tk.text == "[" || tk.text == "{") {
				depth++
			} else if tk.kind == tPunct && (tk.text == ")" || tk.text == "]" || tk.text == "}") {
				depth--
				if depth == 0 {
					break
				}
			} else if tk.kind == tEOF {
				return nil, false, nil
			}
		}
		if j+1 >= len(p.toks) || p.toks[j+1].kind != tPunct || p.toks[j+1].text != "=>" {
			return nil, false, nil
		}
		for k := start + 1; k < j; k++ {
			tk := p.toks[k]
			if tk.kind == tIdent {
				params = append(params, tk.text)
			} else if !(tk.kind == tPunct && tk.text == ",") {
				return nil, true, errors.New("only plain arrow function parameters are supported")
			}
		}
		p.pos = j + 2
	default:
		return nil, false, nil
	}
	if p.isPunct("{") {
		return nil, true, errors.New("arrow function block bodies are not supported")
	}
	body, err := p.parseExpression()
	if err != nil {
		return nil, true, err
	}
	return &arrowNode{params: params, body: body}, true, nil
}

func (p *parser) parseConditional() (node, error) {
	test, err := p.parseBinary(0)
	if err != nil {
		return nil, err
	}
	if !p.isPunct("?") {
		return test, nil
	}
	p.next()
	then, err := p.parseExpression()
	if err != nil {
		return nil, err
	}
	if err := p.expect(":"); err != nil {
		return nil, err
	}
	otherwise, err := p.parseExpression()
	if err != nil {
		return nil, err
	}
	return &condNode{test, then, otherwise}, nil
}

var precedence = map[string]int{
	"??": 1, "||": 1,
	"&&":  2,
	"===": 3, "!==": 3, "==": 3, "!=": 3,
	"<": 4, ">": 4, "<=": 4, ">=": 4,
	"+": 5, "-": 5,
}

func (p *parser) parseBinary(min int) (node, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for {
		t := p.peek()
		prec, ok := precedence[t.text]
		if t.kind != tPunct || !ok || prec < min {
			return left, nil
		}
		p.next()
		right, err := p.parseBinary(prec + 1)
		if err != nil {
			return nil, err
		}
		left = &binaryNode{op: t.text, left: left, right: right}
	}
}

func (p *parser) parseUnary() (node, error) {
	t := p.peek()
	if t.kind == tPunct && (t.text == "!" || t.text == "-" || t.text == "+") {
		p.next()
		operand, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &unaryNode{op: t.text, operand: operand}, nil
	}
	if t.kind == tIdent && t.text == "typeof" {
		p.next()
		operand, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &unaryNode{op: "typeof", operand: operand}, nil
	}
	return p.parsePostfix()
}

func (p *parser) parsePostfix() (node, error) {
	n, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	for {
		switch {
		case p.isPunct("."):
			p.next()
			t := p.next()
			if t.kind != tIdent {
				return nil, fmt.Errorf("expected property name after '.', got %q", t.text)
			}
			n = &memberNode{object: n, name: t.text}
		case p.isPunct("?."):
			p.next()
			switch {
			case p.isPunct("("):
				args, err := p.parseArgs()
				if err != nil {
					return nil, err
				}
				n = &callNode{callee: n, args: args, optional: true}
			case p.isPunct("["):
				p.next()
				index, err := p.parseExpression()
				if err != nil {
					return nil, err
				}
				if err := p.expect("]"); err != nil {
					return nil, err
				}
				n = &memberNode{object: n, index: index, optional: true}
			default:
				t := p.next()
				if t.kind != tIdent {
					return nil, fmt.Errorf("expected property name after '?.', got %q", t.text)
				}
				n = &memberNode{object: n, name: t.text, optional: true}
			}
		case p.isPunct("["):
			p.next()
			index, err := p.parseExpression()
			if err != nil {
				return nil, err
			}
			if err := p.expect("]"); err != nil {
				return nil, err
			}
			n = &memberNode{object: n, index: index}
		case p.isPunct("("):
			args, err := p.parseArgs()
			if err != nil {
				return nil, err
			}
			n = &callNode{callee: n, args: args}
		default:
			return n, nil
		}
	}
}

func (p *parser) parseArgs() ([]node, error) {
	if err := p.expect("("); err != nil {
		return nil, err
	}
	var args []node
	for !p.isPunct(")") {
		arg, err := p.parseExpression()
		if err != nil {
			return nil, err
		}
		args = append(args, arg)
		if !p.isPunct(",") {
			break
		}
		p.next()
	}
	return args, p.expect(")")
}

func (p *parser) parsePrimary() (node, error) {
	t := p.next()
	switch t.kind {
	case tNum:
		return &litNode{t.num}, nil
	case tStr:
		return &litNode{t.text}, nil
	case tIdent:
		switch t.text {
		case "true":
			return &litNode{true}, nil
		case "false":
			return &litNode{false}, nil
		case "null":
			return &litNode{nil}, nil
		}
		return &identNode{t.text}, nil
	case tPunct:
		switch t.text {
		case "(":
			n, err := p.parseExpression()
			if err != nil {
				return nil, err
			}
			return n, p.expect(")")
		case "[":
			arr := &arrayNode{}
			for !p.isPunct("]") {
				item, err := p.parseExpression()
				if err != nil {
					return nil, err
				}
				arr.items = append(arr.items, item)
				if !p.isPunct(",") {
					break
				}
				p.next()
			}
			return arr, p.expect("]")
		case "{":
			obj := &objectNode{}
			for !p.isPunct("}") {
				k := p.next()
				if k.kind != tIdent && k.kind != tStr && k.kind != tNum {
					return nil, fmt.Errorf("unsupported object key %q", k.text)
				}
				key := k.text
				if k.kind == tNum {
					key = formatNumber(k.num)
				}
				var value node
				if p.isPunct(":") {
					p.next()
					var err error
					if value, err = p.parseExpression(); err != nil {
						return nil, err
					}
				} else if k.kind == tIdent {
					value = &identNode{key} // shorthand
				} else {
					return nil, fmt.Errorf("expected ':' after object key %q", key)
				}
				obj.keys = append(obj.keys, key)
				obj.values = append(obj.values, value)
				if !p.isPunct(",") {
					break
				}
				p.next()
			}
			return obj, p.expect("}")
		}
	case tEOF:
		return nil, errors.New("unexpected end of expression")
	}
	return nil, fmt.Errorf("unexpected token %q", t.text)
}

// ---- evaluator ----

type evaluator struct {
	env *Env
}

type scope struct {
	vars   map[string]any
	parent *scope
}

func (s *scope) lookup(name string) (any, bool) {
	for ; s != nil; s = s.parent {
		if v, ok := s.vars[name]; ok {
			return v, true
		}
	}
	return nil, false
}

// jsFunc is a callable value: a whitelisted builtin or an arrow function.
type jsFunc struct {
	name string
	call func(args []any) (any, error)
}

// boundMethod is a whitelisted method looked up on a receiver.
type boundMethod struct {
	recv any
	name string
}

// host objects
type (
	processObj   struct{}
	envObj       struct{}
	ctxObj       struct{}
	jsonObj      struct{}
	pathModule   struct{}
	moduleModule struct{}
	requireObj   struct{ parent string }
)

// errShort signals an optional chain that short-circuited.
var errShort = errors.New("short-circuit")

func (ev *evaluator) eval(n node, sc *scope) (any, error) {
	switch n := n.(type) {
	case *memberNode, *callNode:
		v, err := ev.evalChain(n, sc)
		if errors.Is(err, errShort) {
			return Undefined, nil
		}
		return v, err
	}
	return ev.evalPlain(n, sc)
}

func (ev *evaluator) evalChain(n node, sc *scope) (any, error) {
	switch n := n.(type) {
	case *memberNode:
		obj, err := ev.evalChain(n.object, sc)
		if err != nil {
			return nil, err
		}
		if n.optional && isNullish(obj) {
			return nil, errShort
		}
		name := n.name
		if n.index != nil {
			idx, err := ev.eval(n.index, sc)
			if err != nil {
				return nil, err
			}
			if f, ok := idx.(float64); ok {
				if arr, ok := asSlice(obj); ok {
					if i := int(f); float64(i) == f && i >= 0 && i < len(arr) {
						return arr[i], nil
					}
					return Undefined, nil
				}
			}
			name = toString(idx)
		}
		return ev.member(obj, name)
	case *callNode:
		callee, err := ev.evalChain(n.callee, sc)
		if err != nil {
			return nil, err
		}
		if n.optional && isNullish(callee) {
			return nil, errShort
		}
		args := make([]any, len(n.args))
		for i, a := range n.args {
			if args[i], err = ev.eval(a, sc); err != nil {
				return nil, err
			}
		}
		return ev.call(callee, args, n.callee)
	}
	return ev.evalPlain(n, sc)
}

func (ev *evaluator) evalPlain(n node, sc *scope) (any, error) {
	switch n := n.(type) {
	case *litNode:
		return n.value, nil
	case *identNode:
		if v, ok := sc.lookup(n.name); ok {
			return v, nil
		}
		return ev.global(n.name)
	case *arrayNode:
		out := make([]any, 0, len(n.items))
		for _, item := range n.items {
			v, err := ev.eval(item, sc)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case *objectNode:
		out := make(map[string]any, len(n.keys))
		for i, k := range n.keys {
			v, err := ev.eval(n.values[i], sc)
			if err != nil {
				return nil, err
			}
			out[k] = v
		}
		return out, nil
	case *unaryNode:
		if n.op == "typeof" {
			if id, ok := n.operand.(*identNode); ok {
				if _, found := sc.lookup(id.name); !found {
					if _, err := ev.global(id.name); err != nil {
						return "undefined", nil
					}
				}
			}
			v, err := ev.eval(n.operand, sc)
			if err != nil {
				return nil, err
			}
			return typeOf(v), nil
		}
		v, err := ev.eval(n.operand, sc)
		if err != nil {
			return nil, err
		}
		switch n.op {
		case "!":
			return !truthy(v), nil
		case "-":
			return -toNumber(v), nil
		default:
			return toNumber(v), nil
		}
	case *binaryNode:
		left, err := ev.eval(n.left, sc)
		if err != nil {
			return nil, err
		}
		switch n.op {
		case "&&":
			if !truthy(left) {
				return left, nil
			}
			return ev.eval(n.right, sc)
		case "||":
			if truthy(left) {
				return left, nil
			}
			return ev.eval(n.right, sc)
		case "??":
			if !isNullish(left) {
				return left, nil
			}
			return ev.eval(n.right, sc)
		}
		right, err := ev.eval(n.right, sc)
		if err != nil {
			return nil, err
		}
		switch n.op {
		case "===":
			return strictEqual(left, right), nil
		case "!==":
			return !strictEqual(left, right), nil
		case "==":
			return looseEqual(left, right), nil
		case "!=":
			return !looseEqual(left, right), nil
		case "+":
			_, ls := left.(string)
			_, rs := right.(string)
			if ls || rs {
				return toString(left) + toString(right), nil
			}
			return toNumber(left) + toNumber(right), nil
		case "-":
			return toNumber(left) - toNumber(right), nil
		case "<", ">", "<=", ">=":
			if ls, ok := left.(string); ok {
				if rs, ok := right.(string); ok {
					return compare(n.op, strings.Compare(ls, rs), 0), nil
				}
			}
			l, r := toNumber(left), toNumber(right)
			if math.IsNaN(l) || math.IsNaN(r) {
				return false, nil
			}
			switch n.op {
			case "<":
				return l < r, nil
			case ">":
				return l > r, nil
			case "<=":
				return l <= r, nil
			default:
				return l >= r, nil
			}
		}
		return nil, fmt.Errorf("unsupported operator %s", n.op)
	case *condNode:
		test, err := ev.eval(n.test, sc)
		if err != nil {
			return nil, err
		}
		if truthy(test) {
			return ev.eval(n.then, sc)
		}
		return ev.eval(n.otherwise, sc)
	case *arrowNode:
		return jsFunc{name: "anonymous", call: func(args []any) (any, error) {
			vars := make(map[string]any, len(n.params))
			for i, name := range n.params {
				if i < len(args) {
					vars[name] = args[i]
				} else {
					vars[name] = Undefined
				}
			}
			return ev.eval(n.body, &scope{vars: vars, parent: sc})
		}}, nil
	}
	return nil, fmt.Errorf("unsupported syntax %T", n)
}

func compare(op string, c, _ int) bool {
	switch op {
	case "<":
		return c < 0
	case ">":
		return c > 0
	case "<=":
		return c <= 0
	}
	return c >= 0
}

func (ev *evaluator) global(name string) (any, error) {
	switch name {
	case "undefined":
		return Undefined, nil
	case "NaN":
		return math.NaN(), nil
	case "Infinity":
		return math.Inf(1), nil
	case "process":
		return processObj{}, nil
	case "ctx":
		return ctxObj{}, nil
	case "baseUrl":
		return ev.env.BaseURL, nil
	case "JSON":
		return jsonObj{}, nil
	case "Number":
		return jsFunc{name: "Number", call: func(args []any) (any, error) {
			if len(args) == 0 {
				return 0.0, nil
			}
			return toNumber(args[0]), nil
		}}, nil
	case "String":
		return jsFunc{name: "String", call: func(args []any) (any, error) {
			if len(args) == 0 {
				return "", nil
			}
			return toString(args[0]), nil
		}}, nil
	case "Boolean":
		return jsFunc{name: "Boolean", call: func(args []any) (any, error) {
			return len(args) > 0 && truthy(args[0]), nil
		}}, nil
	case "dshHomePath":
		if fn, ok := ev.serviceFunc("dshHomePath"); ok {
			return fn, nil
		}
		return jsFunc{name: "dshHomePath", call: func(args []any) (any, error) {
			if ev.env.HomePath == nil {
				return nil, &UnavailableError{What: "dshHomePath"}
			}
			return ev.env.HomePath(PathSegments(args)...)
		}}, nil
	case "dshPath":
		if fn, ok := ev.serviceFunc("dshPath"); ok {
			return fn, nil
		}
		return jsFunc{name: "dshPath", call: func(args []any) (any, error) {
			if ev.env.CategoryPath == nil {
				return nil, &UnavailableError{What: "dshPath"}
			}
			return ev.categoryPath(args)
		}}, nil
	}
	// `with (ctx)`: a bare identifier may name a ctx property (a service).
	if ev.env.Service != nil {
		if v, ok := ev.env.Service(name); ok {
			return v, nil
		}
	}
	return nil, fmt.Errorf("%s is not defined (not in the !!js whitelist)", name)
}

// serviceFunc resolves one host-function service of the evaluating context.
// DSH provides `dshHomePath`/`dshPath` as context services, so `with (ctx)`
// reaches them as bare names and `ctx.dshHomePath(...)` reaches them on the
// context object; both paths end here.
func (ev *evaluator) serviceFunc(name string) (HostFunc, bool) {
	if ev.env.Service == nil {
		return nil, false
	}
	value, ok := ev.env.Service(name)
	if !ok || value == nil {
		return nil, false
	}
	switch fn := value.(type) {
	case HostFunc:
		return fn, true
	case func(args []any) (any, error):
		return HostFunc(fn), true
	}
	return nil, false
}

// PathSegments renders evaluated `!!js` arguments as the path segments they
// name (JavaScript's `String(value)` for the scalars a config expression
// produces). A host that provides `dshHomePath`/`dshPath` as a service receives
// raw arguments and uses this to answer the way the whitelisted function does.
func PathSegments(args []any) []string {
	out := make([]string, len(args))
	for i, arg := range args {
		out[i] = toString(arg)
	}
	return out
}

// CategoryPathLocation reads `dshPath(category, ...segments)` arguments: DSH's
// location is a category name, or a `{category, dshHome}` object whose home
// override a `!!js` expression cannot carry (the home is the host's, and DSH's
// own expressions never pass one).
func CategoryPathLocation(args []any) (string, []string, error) {
	if len(args) == 0 {
		return "", nil, fmt.Errorf("dshPath requires a category")
	}
	category := toString(args[0])
	rest := args[1:]
	if location, ok := args[0].(map[string]any); ok {
		if override, present := location["dshHome"]; present && !isNullish(override) {
			return "", nil, fmt.Errorf("dshPath: an explicit dshHome override is not available to a !!js expression")
		}
		category = toString(location["category"])
	}
	if category == "undefined" || category == "" {
		return "", nil, fmt.Errorf("dshPath requires a category")
	}
	return category, PathSegments(rest), nil
}

// categoryPath answers `dshPath` through the host hook.
func (ev *evaluator) categoryPath(args []any) (any, error) {
	category, rest, err := CategoryPathLocation(args)
	if err != nil {
		return nil, err
	}
	return ev.env.CategoryPath(category, rest...)
}

func (ev *evaluator) member(obj any, name string) (any, error) {
	switch o := obj.(type) {
	case nil, undefinedValue:
		return nil, fmt.Errorf("Cannot read properties of %s (reading '%s')", toString(obj), name)
	case processObj:
		switch name {
		case "env":
			return envObj{}, nil
		case "platform":
			return ev.env.Platform, nil
		case "execPath":
			if ev.env.ExecPath == nil {
				return nil, &UnavailableError{What: "process.execPath"}
			}
			return ev.env.ExecPath()
		case "cwd", "getBuiltinModule":
			return boundMethod{o, name}, nil
		}
	case envObj:
		if ev.env.LookupEnv != nil {
			if v, ok := ev.env.LookupEnv(name); ok {
				return v, nil
			}
		}
		return Undefined, nil
	case ctxObj:
		switch name {
		case "get":
			return boundMethod{o, name}, nil
		case "baseUrl":
			return ev.env.BaseURL, nil
		}
		if ev.env.Service != nil {
			if v, ok := ev.env.Service(name); ok && v != nil {
				return v, nil
			}
		}
		return Undefined, nil
	case jsonObj:
		if name == "parse" || name == "stringify" {
			return boundMethod{o, name}, nil
		}
	case pathModule:
		switch name {
		case "join", "dirname", "basename", "resolve":
			return boundMethod{o, name}, nil
		case "sep":
			return string(filepath.Separator), nil
		}
	case moduleModule:
		if name == "createRequire" {
			return boundMethod{o, name}, nil
		}
	case requireObj:
		if name == "resolve" {
			return boundMethod{o, name}, nil
		}
	case string:
		switch name {
		case "length":
			return float64(len([]rune(o))), nil
		case "split", "trim", "replace", "includes", "startsWith", "endsWith", "toLowerCase", "toUpperCase":
			return boundMethod{o, name}, nil
		}
	case jsFunc, boundMethod, HostFunc:
	default:
		if arr, ok := asSlice(obj); ok {
			switch name {
			case "length":
				return float64(len(arr)), nil
			case "map", "filter", "includes", "join":
				return boundMethod{arr, name}, nil
			}
			break
		}
		if m, ok := asMap(obj); ok {
			if v, ok := m[name]; ok {
				return v, nil
			}
			return Undefined, nil
		}
		if g, ok := obj.(PropertyGetter); ok {
			if v, ok := g.JSProperty(name); ok {
				return v, nil
			}
			return Undefined, nil
		}
		if v, ok := reflectMember(obj, name); ok {
			return v, nil
		}
		// a missing property of data (numbers, booleans, struct fields) is undefined
		return Undefined, nil
	}
	return nil, fmt.Errorf("%s.%s is not in the !!js whitelist", describe(obj), name)
}

func describe(v any) string {
	switch v.(type) {
	case processObj:
		return "process"
	case envObj:
		return "process.env"
	case ctxObj:
		return "ctx"
	case jsonObj:
		return "JSON"
	case pathModule:
		return "node:path"
	case moduleModule:
		return "node:module"
	case requireObj:
		return "require"
	case string:
		return "String"
	case jsFunc, boundMethod, HostFunc:
		return "Function"
	}
	return typeOf(v)
}

// reflectMember reads an exported struct field (by json tag or name) or a map entry.
func reflectMember(obj any, name string) (any, bool) {
	rv := reflect.ValueOf(obj)
	for rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface {
		if rv.IsNil() {
			return nil, false
		}
		rv = rv.Elem()
	}
	switch rv.Kind() {
	case reflect.Struct:
		rt := rv.Type()
		for i := 0; i < rt.NumField(); i++ {
			f := rt.Field(i)
			if !f.IsExported() {
				continue
			}
			tag := strings.Split(f.Tag.Get("json"), ",")[0]
			if tag == name || tag == "" && strings.EqualFold(f.Name, name) {
				return normalizeHost(rv.Field(i).Interface()), true
			}
		}
	case reflect.Map:
		if rv.Type().Key().Kind() == reflect.String {
			v := rv.MapIndex(reflect.ValueOf(name).Convert(rv.Type().Key()))
			if v.IsValid() {
				return normalizeHost(v.Interface()), true
			}
			return Undefined, true
		}
	}
	return nil, false
}

// normalizeHost converts Go scalars to expression values (numbers are float64).
func normalizeHost(v any) any {
	switch x := v.(type) {
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case int32:
		return float64(x)
	case uint:
		return float64(x)
	case uint64:
		return float64(x)
	case uint32:
		return float64(x)
	case float32:
		return float64(x)
	case []string:
		out := make([]any, len(x))
		for i, s := range x {
			out[i] = s
		}
		return out
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil
		}
		switch rv.Elem().Kind() {
		case reflect.Bool, reflect.String, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
			reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64:
			return normalizeHost(rv.Elem().Interface())
		}
	}
	return v
}

func (ev *evaluator) call(callee any, args []any, calleeNode node) (any, error) {
	arg := func(i int) any {
		if i < len(args) {
			return args[i]
		}
		return Undefined
	}
	switch f := callee.(type) {
	case jsFunc:
		return f.call(args)
	case HostFunc:
		return f.JSApply(args)
	case boundMethod:
		switch r := f.recv.(type) {
		case processObj:
			switch f.name {
			case "cwd":
				if ev.env.Cwd == nil {
					return nil, &UnavailableError{What: "process.cwd"}
				}
				return ev.env.Cwd()
			case "getBuiltinModule":
				switch toString(arg(0)) {
				case "node:path", "path":
					return pathModule{}, nil
				case "node:module", "module":
					return moduleModule{}, nil
				}
				return nil, fmt.Errorf("process.getBuiltinModule(%q) is not in the !!js whitelist", toString(arg(0)))
			}
		case ctxObj:
			name := toString(arg(0))
			if ev.env.Service != nil {
				if v, ok := ev.env.Service(name); ok && v != nil {
					return v, nil
				}
			}
			return Undefined, nil
		case jsonObj:
			if f.name == "parse" {
				var out any
				if err := json.Unmarshal([]byte(toString(arg(0))), &out); err != nil {
					return nil, fmt.Errorf("JSON.parse: %v", err)
				}
				return out, nil
			}
			b, err := json.Marshal(toPlain(arg(0)))
			if err != nil {
				return nil, err
			}
			return string(b), nil
		case pathModule:
			strs := make([]string, len(args))
			for i, a := range args {
				strs[i] = toString(a)
			}
			switch f.name {
			case "join":
				if len(strs) == 0 {
					return ".", nil
				}
				return filepath.Join(strs...), nil
			case "dirname":
				return filepath.Dir(toString(arg(0))), nil
			case "basename":
				return filepath.Base(toString(arg(0))), nil
			case "resolve":
				out := ""
				for _, s := range strs {
					if filepath.IsAbs(s) {
						out = s
					} else if s != "" {
						out = filepath.Join(out, s)
					}
				}
				if !filepath.IsAbs(out) {
					if ev.env.Cwd == nil {
						return nil, &UnavailableError{What: "process.cwd"}
					}
					cwd, err := ev.env.Cwd()
					if err != nil {
						return nil, err
					}
					out = filepath.Join(cwd, out)
				}
				return filepath.Clean(out), nil
			}
		case moduleModule:
			return requireObj{parent: toString(arg(0))}, nil
		case requireObj:
			if ev.env.Resolve == nil {
				return nil, &UnavailableError{What: "createRequire(...).resolve"}
			}
			return ev.env.Resolve(toString(arg(0)), r.parent)
		case string:
			switch f.name {
			case "split":
				sep := arg(0)
				if sep == Undefined {
					return []any{r}, nil
				}
				parts := strings.Split(r, toString(sep))
				out := make([]any, len(parts))
				for i, s := range parts {
					out[i] = s
				}
				return out, nil
			case "trim":
				return strings.TrimSpace(r), nil
			case "replace":
				return strings.Replace(r, toString(arg(0)), toString(arg(1)), 1), nil
			case "includes":
				return strings.Contains(r, toString(arg(0))), nil
			case "startsWith":
				return strings.HasPrefix(r, toString(arg(0))), nil
			case "endsWith":
				return strings.HasSuffix(r, toString(arg(0))), nil
			case "toLowerCase":
				return strings.ToLower(r), nil
			case "toUpperCase":
				return strings.ToUpper(r), nil
			}
		case []any:
			switch f.name {
			case "includes":
				for _, item := range r {
					if strictEqual(item, arg(0)) {
						return true, nil
					}
				}
				return false, nil
			case "join":
				sep := ","
				if a := arg(0); a != Undefined {
					sep = toString(a)
				}
				strs := make([]string, len(r))
				for i, item := range r {
					if !isNullish(item) {
						strs[i] = toString(item)
					}
				}
				return strings.Join(strs, sep), nil
			case "map", "filter":
				fn, ok := arg(0).(jsFunc)
				if !ok {
					return nil, fmt.Errorf("Array.%s requires a function", f.name)
				}
				out := []any{}
				for i, item := range r {
					v, err := fn.call([]any{item, float64(i)})
					if err != nil {
						return nil, err
					}
					if f.name == "map" {
						out = append(out, v)
					} else if truthy(v) {
						out = append(out, item)
					}
				}
				return out, nil
			}
		}
		return nil, fmt.Errorf("%s.%s() is not in the !!js whitelist", describe(f.recv), f.name)
	}
	return nil, fmt.Errorf("%s is not a function", describeNode(calleeNode))
}

func describeNode(n node) string {
	switch n := n.(type) {
	case *identNode:
		return n.name
	case *memberNode:
		if n.index == nil {
			return describeNode(n.object) + "." + n.name
		}
		return describeNode(n.object) + "[...]"
	case *callNode:
		return describeNode(n.callee) + "(...)"
	}
	return "expression"
}

// ---- JS value semantics ----

func isNullish(v any) bool { return v == nil || v == Undefined }

func truthy(v any) bool {
	switch x := v.(type) {
	case nil, undefinedValue:
		return false
	case bool:
		return x
	case float64:
		return x != 0 && !math.IsNaN(x)
	case string:
		return x != ""
	}
	return true
}

func typeOf(v any) string {
	switch v.(type) {
	case undefinedValue:
		return "undefined"
	case bool:
		return "boolean"
	case float64:
		return "number"
	case string:
		return "string"
	case jsFunc, boundMethod, HostFunc:
		return "function"
	}
	return "object"
}

func toNumber(v any) float64 {
	switch x := v.(type) {
	case nil:
		return 0
	case undefinedValue:
		return math.NaN()
	case bool:
		if x {
			return 1
		}
		return 0
	case float64:
		return x
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0
		}
		if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
			if u, err := strconv.ParseUint(s[2:], 16, 64); err == nil {
				return float64(u)
			}
			return math.NaN()
		}
		switch s {
		case "Infinity", "+Infinity":
			return math.Inf(1)
		case "-Infinity":
			return math.Inf(-1)
		}
		if strings.ContainsAny(s, "_xXpPnN") || strings.Contains(strings.ToLower(s), "inf") {
			return math.NaN()
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return math.NaN()
		}
		return f
	}
	n := normalizeHost(v)
	if f, ok := n.(float64); ok {
		return f
	}
	return math.NaN()
}

func formatNumber(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == math.Trunc(f) && math.Abs(f) < 1e21:
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

func toString(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case undefinedValue:
		return "undefined"
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return formatNumber(x)
	case string:
		return x
	case []any:
		parts := make([]string, len(x))
		for i, item := range x {
			if !isNullish(item) {
				parts[i] = toString(item)
			}
		}
		return strings.Join(parts, ",")
	case jsFunc, boundMethod, HostFunc:
		return "function"
	}
	if f, ok := normalizeHost(v).(float64); ok {
		return formatNumber(f)
	}
	if _, ok := asMap(v); ok {
		return "[object Object]"
	}
	return fmt.Sprint(v)
}

func strictEqual(a, b any) bool {
	a, b = normalizeHost(a), normalizeHost(b)
	switch x := a.(type) {
	case nil:
		return b == nil
	case undefinedValue:
		return b == Undefined
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	case float64:
		y, ok := b.(float64)
		return ok && x == y
	case string:
		y, ok := b.(string)
		return ok && x == y
	}
	ra, rb := reflect.ValueOf(a), reflect.ValueOf(b)
	if ra.Kind() != rb.Kind() {
		return false
	}
	switch ra.Kind() {
	case reflect.Map, reflect.Slice, reflect.Pointer, reflect.Func:
		return ra.Pointer() == rb.Pointer()
	}
	return a == b
}

func looseEqual(a, b any) bool {
	if isNullish(a) || isNullish(b) {
		return isNullish(a) && isNullish(b)
	}
	if strictEqual(a, b) {
		return true
	}
	switch a.(type) {
	case float64, string, bool:
		switch b.(type) {
		case float64, string, bool:
			return toNumber(a) == toNumber(b)
		}
	}
	return false
}

// toPlain converts expression values to JSON-encodable values.
func toPlain(v any) any {
	switch x := v.(type) {
	case undefinedValue:
		return nil
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = toPlain(item)
		}
		return out
	}
	if m, ok := asMap(v); ok {
		out := make(map[string]any, len(m))
		for k, item := range m {
			if item == Undefined {
				continue
			}
			out[k] = toPlain(item)
		}
		return out
	}
	return v
}
