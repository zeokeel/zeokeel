// Go-only test: the host-side JavaScript syntax pre-check (script_syntax.go).

package ptcruntimenode

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeNode writes an executable `node` stand-in that records how it was
// invoked (argv to `record`, stdin to `record.stdin`) and replays reply, so
// the check's plumbing is testable without a real engine.
func fakeNode(t *testing.T, reply string) (path, record string) {
	t.Helper()
	dir := t.TempDir()
	record = filepath.Join(dir, "record")
	replyPath := filepath.Join(dir, "reply.json")
	if err := os.WriteFile(replyPath, []byte(reply), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"--version\" ]; then echo v24.22.3; exit 0; fi\n" +
		"printf '%s\\n' \"$#\" > '" + record + "'\n" +
		"printf '%s\\n' \"$@\" >> '" + record + "'\n" +
		"cat > '" + record + ".stdin'\n" +
		"cat '" + replyPath + "'\n"
	path = filepath.Join(dir, "node")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, record
}

func TestCheckScriptSyntaxMapsTheEngineFailure(t *testing.T) {
	program := "(async () => {\nreturn (((\n})()"
	node, record := fakeNode(t, `{"parseError":{"text":"SyntaxError: Unexpected token '}'","name":"SyntaxError","message":"Unexpected token '}'"}}`+"\n")
	parseError, err := CheckScriptSyntax(node, program, "workflow:review")
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if parseError == nil {
		t.Fatal("an unparseable program must report the engine failure")
	}
	if parseError.Text != "SyntaxError: Unexpected token '}'" || parseError.Name != "SyntaxError" ||
		parseError.Message != "Unexpected token '}'" || parseError.Error() != parseError.Text {
		t.Fatalf("parse error = %+v", parseError)
	}
	// The program travels on stdin, never in argv (no `ps` exposure).
	argv, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(argv), "return (((") {
		t.Fatalf("the program must not travel in argv: %s", argv)
	}
	if !strings.Contains(string(argv), "--input-type=module") || !strings.Contains(string(argv), "--eval") {
		t.Fatalf("argv = %s", argv)
	}
	stdin, err := os.ReadFile(record + ".stdin")
	if err != nil {
		t.Fatal(err)
	}
	var request scriptSyntaxRequest
	if err := json.Unmarshal(stdin, &request); err != nil {
		t.Fatalf("the helper request must be one JSON document: %v", err)
	}
	if request.Program != program || request.Filename != "workflow:review" {
		t.Fatalf("request = %q %q", request.Program, request.Filename)
	}
}

func TestCheckScriptSyntaxReportsAParsingProgram(t *testing.T) {
	node, _ := fakeNode(t, `{"parseError":null}`+"\n")
	parseError, err := CheckScriptSyntax(node, "(async () => {\nreturn 1\n})()", "workflow:review")
	if err != nil || parseError != nil {
		t.Fatalf("check = %v, %v", parseError, err)
	}
}

func TestCheckScriptSyntaxReportsAnUnusableHelper(t *testing.T) {
	// A helper that replies with something other than its protocol cannot be
	// trusted: the check is unavailable, not a verdict on the program.
	node, _ := fakeNode(t, "not a reply\n")
	if _, err := CheckScriptSyntax(node, "(async () => {})()", "workflow:review"); !errors.Is(err, ErrNodeUnavailable) {
		t.Fatalf("garbage reply = %v", err)
	}
	// A helper that exits non-zero is unavailable too, never a parse failure.
	node, _ = fakeNode(t, "")
	if err := os.Remove(filepath.Join(filepath.Dir(node), "reply.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckScriptSyntax(node, "(async () => {})()", "workflow:review"); !errors.Is(err, ErrNodeUnavailable) {
		t.Fatalf("failing helper = %v", err)
	}
	// A missing executable is unavailable.
	if _, err := CheckScriptSyntax(filepath.Join(t.TempDir(), "missing", "node"), "(async () => {})()", "workflow:review"); !errors.Is(err, ErrNodeUnavailable) {
		t.Fatalf("missing node = %v", err)
	}
}

func TestCheckScriptSyntaxWithRealNode(t *testing.T) {
	requireNode(t)
	node, err := LocateNode()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		program string
		reject  bool
	}{
		// A top-level `return` is valid only because the engine wraps the body
		// in an async arrow, exactly as DSH's `assertBodyParses` does.
		{"top-level return parses inside the wrapper", "(async () => {\nreturn 1\n})()", false},
		{"top-level await parses inside the async wrapper", "(async () => {\nawait 1\nreturn 1\n})()", false},
		{"unbalanced parens", "(async () => {\nreturn (((\n})()", true},
		{"module syntax is not a classic script", "(async () => {\nimport x from 'y'\nreturn 1\n})()", true},
		{"duplicate declaration", "(async () => {\nvar a = 1\nlet a = 2\nreturn a\n})()", true},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			parseError, err := CheckScriptSyntax(node, test.program, "workflow:review")
			if err != nil {
				t.Fatalf("check: %v", err)
			}
			if !test.reject {
				if parseError != nil {
					t.Fatalf("a parsing program reported %+v", parseError)
				}
				return
			}
			if parseError == nil {
				t.Fatal("an unparseable program passed the check")
			}
			// DSH's message interpolates `String(error)`; the class name and
			// message are the same engine values.
			if parseError.Name != "SyntaxError" || !strings.HasPrefix(parseError.Text, "SyntaxError: ") ||
				parseError.Text != parseError.Name+": "+parseError.Message || parseError.Message == "" {
				t.Fatalf("parse error = %+v", parseError)
			}
		})
	}
	// The likeliest authoring slip keeps the engine's own wording, which is the
	// text DSH's WorkflowError interpolates.
	parseError, err := CheckScriptSyntax(node, "(async () => {\nreturn (((\n})()", "workflow:review")
	if err != nil || parseError == nil {
		t.Fatalf("check = %v, %v", parseError, err)
	}
	if parseError.Text != "SyntaxError: Unexpected token '}'" {
		t.Fatalf("text = %q (a V8 phrasing change; DSH interpolates the same text)", parseError.Text)
	}
}
