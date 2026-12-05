// Port of the remaining program-output cases of DSH
// packages/ptc-runtime/ptc-runtime-node/tests/output.spec.ts: exception after
// overflow, discarded completions, and native console capture in every
// execution mode, on the user's Node.

package ptcruntimenode

import (
	"context"
	"reflect"
	"strings"
	"testing"

	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
)

var consoleOutputModes = []runtimeMode{
	{"per-call", map[string]any{"executionMode": ExecutionPerCall}, false},
	{"persistent-in-memory", map[string]any{"executionMode": ExecutionPersistentInMemory, "replScoped": false}, true},
	{"persistent-in-memory scoped", map[string]any{"executionMode": ExecutionPersistentInMemory, "replScoped": true}, true},
	{"vm-script", map[string]any{"executionMode": ExecutionVMScript}, false},
	{"vm-script persistent", map[string]any{"executionMode": ExecutionVMScript, "scriptPersistence": true}, true},
}

// consoleProgram turns an expression completion into this mode's syntax.
func consoleCompletion(mode runtimeMode, expression string) string {
	if mode.config["executionMode"] == ExecutionPerCall {
		return "return " + expression
	}
	return expression
}

func TestOutputContinuesAfterMissingFieldsAndErrors(t *testing.T) {
	program := `
        const result = await tools.edit({});
        inspect({ path: result.path, operation: result.operation });
        inspect(new Error('inspection detail'));
        await tools.test({});
      `
	for _, mode := range consoleOutputModes {
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			h := setupRuntime(t, mode, nil, "")
			var calls []string
			bindings := tools(map[string]ptcruntime.PtcBindingFunction{
				"edit": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
					calls = append(calls, "edit")
					return map[string]any{"path": "/file.ts", "before": "before", "after": "after"}, nil
				},
				"test": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
					calls = append(calls, "test")
					return nil, nil
				},
			})
			result := h.exec(t, ptcruntime.PtcRunRequest{Program: program, Bindings: bindings, DiscardCompletion: true})
			if result.Error != nil {
				t.Fatalf("%+v", result.Error)
			}
			if !reflect.DeepEqual(calls, []string{"edit", "test"}) {
				t.Fatalf("%v", calls)
			}
			// Go object keys are sorted on the wire: path before operation.
			if got := texts(result)[0]; got != "{ path: '/file.ts', operation: undefined }\n" {
				t.Fatalf("%q", got)
			}
			if !strings.Contains(texts(result)[1], "Error: inspection detail") {
				t.Fatalf("%q", texts(result)[1])
			}
		})
	}
}

func TestOutputDisplaysCompleteArraysAndDeepObjects(t *testing.T) {
	program := `inspect({
        lines: Array.from({ length: 330 }, (_, index) => ({ number: index + 1, text: "line " + (index + 1) })),
        text: "x".repeat(12000),
        nested: { a: { b: { c: { d: { e: { answer: 42 } } } } } },
      })`
	for _, mode := range consoleOutputModes {
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			h := setupRuntime(t, mode, nil, "")
			result := h.exec(t, ptcruntime.PtcRunRequest{Program: program, DiscardCompletion: true})
			if result.Error != nil {
				t.Fatalf("%+v", result.Error)
			}
			if len(result.Output) != 1 || result.Output[0].Type != "text" {
				t.Fatalf("%v", blockTypes(result))
			}
			text := result.Output[0].Text
			for _, part := range []string{"number: 330", "line 330", strings.Repeat("x", 12000), "answer: 42"} {
				if !strings.Contains(text, part) {
					t.Fatalf("inspected text lost %q", part[:min(len(part), 24)])
				}
			}
		})
	}
}

func TestOutputReportsAnExceptionAfterOverflow(t *testing.T) {
	for _, mode := range consoleOutputModes {
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			h := setupRuntime(t, mode, map[string]any{"maxOutputBytes": 64}, "")
			result := h.exec(t, ptcruntime.PtcRunRequest{
				Program: `inspect("x".repeat(512)); await tools.barrier({}); throw "failure after overflow"`,
				Bindings: tools(map[string]ptcruntime.PtcBindingFunction{
					"barrier": func(context.Context, any) (ptcruntime.PtcJsonValue, error) { return nil, nil },
				}),
				DiscardCompletion: true,
			})
			message := "failure after overflow"
			if mode.config["executionMode"] == ExecutionPersistentInMemory && mode.config["replScoped"] == false {
				message = "Uncaught 'failure after overflow'"
			}
			failure := result.Error
			if failure == nil || failure.Kind != "exception" || failure.Message != message {
				t.Fatalf("%+v", failure)
			}
			if !result.OutputTruncated {
				t.Fatal("output was not truncated")
			}
			want := strings.Repeat("x", 60-len(marshalJS(message)))
			if len(texts(result)) != 1 || texts(result)[0] != want {
				t.Fatalf("%d %q", len(texts(result)), texts(result))
			}
		})
	}
}

func TestOutputDiscardsCompletionValues(t *testing.T) {
	for _, mode := range consoleOutputModes {
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			h := setupRuntime(t, mode, nil, "")
			object := h.exec(t, ptcruntime.PtcRunRequest{
				Program:           consoleCompletion(mode, `({ get value() { throw new Error("completion getter ran") } })`),
				DiscardCompletion: true,
			})
			if object.Error != nil || len(object.Output) != 0 || object.HasValue {
				t.Fatalf("%+v %v %v", object.Error, object.Output, object.HasValue)
			}
			bigint := h.exec(t, ptcruntime.PtcRunRequest{Program: consoleCompletion(mode, "42n"), DiscardCompletion: true})
			if bigint.Error != nil || bigint.HasValue {
				t.Fatalf("%+v %v", bigint.Error, bigint.HasValue)
			}
			captured := h.exec(t, ptcruntime.PtcRunRequest{
				Program:           `inspect("selected"); ` + consoleCompletion(mode, `"hidden"`),
				DiscardCompletion: true,
			})
			if captured.Error != nil || !reflect.DeepEqual(texts(captured), []string{"selected\n"}) || captured.HasValue {
				t.Fatalf("%+v %v %v", captured.Error, texts(captured), captured.HasValue)
			}
		})
	}
}

func TestOutputCapturesNativeConsoleMethods(t *testing.T) {
	program := `
      inspect(typeof console, console === globalThis.console);
      for (const method of ['log', 'info', 'warn', 'error', 'debug']) {
        console[method](method);
      }
      console.dir({ native: true });
      inspect("after");
    `
	for _, mode := range consoleOutputModes {
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			h := setupRuntime(t, mode, nil, "")
			result := h.exec(t, ptcruntime.PtcRunRequest{Program: program, DiscardCompletion: true})
			if result.Error != nil {
				t.Fatalf("%+v", result.Error)
			}
			want := []string{"object true\n", "log\n", "info\n", "warn\n", "error\n", "debug\n", "{ native: true }\n", "after\n"}
			if !reflect.DeepEqual(texts(result), want) {
				t.Fatalf("%v", texts(result))
			}
			if !strings.Contains(h.runtime.ExecutionInstructions(), "Use inspect(...values) to display output. Do not use console.") {
				t.Fatal("execution instructions lost the console guidance")
			}
		})
	}
}

func TestOutputPreservesRawWritesAndBlankLines(t *testing.T) {
	program := `process.stdout.write("a"); process.stdout.write("b"); inspect("c"); console.log("d"); inspect(); inspect(""); process.stderr.write("e")`
	for _, mode := range consoleOutputModes {
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			h := setupRuntime(t, mode, nil, "")
			result := h.exec(t, ptcruntime.PtcRunRequest{Program: program, DiscardCompletion: true})
			if result.Error != nil {
				t.Fatalf("%+v", result.Error)
			}
			if joined := strings.Join(texts(result), ""); joined != "abc\nd\n\n\ne" {
				t.Fatalf("%q", joined)
			}
		})
	}
}

func TestOutputAllowsLocalConsoleDeclarations(t *testing.T) {
	source := `const console = { value: 42 }; inspect(console.value)`
	for _, mode := range consoleOutputModes {
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			h := setupRuntime(t, mode, nil, "")
			program := source
			if mode.config["executionMode"] != ExecutionPerCall {
				program = "{ " + source + " }"
			}
			local := h.exec(t, ptcruntime.PtcRunRequest{Program: program, DiscardCompletion: true})
			if local.Error != nil || !reflect.DeepEqual(texts(local), []string{"42\n"}) {
				t.Fatalf("%+v %v", local.Error, texts(local))
			}
			if !mode.retained {
				return
			}
			if result := h.exec(t, ptcruntime.PtcRunRequest{Program: `var console = { value: 17 }`, DiscardCompletion: true}); result.Error != nil {
				t.Fatalf("%+v", result.Error)
			}
			read := h.exec(t, ptcruntime.PtcRunRequest{Program: `inspect(console.value)`, DiscardCompletion: true})
			if read.Error != nil || !reflect.DeepEqual(texts(read), []string{"17\n"}) {
				t.Fatalf("%+v %v", read.Error, texts(read))
			}
		})
	}
}

func TestOutputProvidesRemainingConsoleMethods(t *testing.T) {
	program := `
      console.table({ native: 42 });
      console.assert(false, "assertion");
      console.count("counter");
      console.countReset("counter");
      console.group("group");
      console.groupEnd();
      console.time("timer");
      console.timeEnd("timer");
    `
	for _, mode := range consoleOutputModes {
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			h := setupRuntime(t, mode, nil, "")
			result := h.exec(t, ptcruntime.PtcRunRequest{Program: program, DiscardCompletion: true})
			if result.Error != nil {
				t.Fatalf("%+v", result.Error)
			}
			text := strings.Join(texts(result), "")
			for _, expected := range []string{"native", "42", "Assertion failed: assertion", "counter: 1", "group", "timer:"} {
				if !strings.Contains(text, expected) {
					t.Fatalf("console output lost %q: %q", expected, text)
				}
			}
		})
	}
}

func TestOutputCapturesConsoleFromImportedModules(t *testing.T) {
	source := `console.warn("module warning"); console.dir({ dependency: true });`
	specifier := "data:text/javascript," + encodeModuleSource(source)
	program := `await import("` + specifier + `")`
	for _, mode := range consoleOutputModes {
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			h := setupRuntime(t, mode, nil, "")
			result := h.exec(t, ptcruntime.PtcRunRequest{Program: program, DiscardCompletion: true})
			if result.Error != nil {
				t.Fatalf("%+v", result.Error)
			}
			want := []string{"module warning\n", "{ dependency: true }\n"}
			if !reflect.DeepEqual(texts(result), want) {
				t.Fatalf("%v", texts(result))
			}
		})
	}
}

func TestOutputPreservesRequestedCompletionValues(t *testing.T) {
	for _, mode := range consoleOutputModes {
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			h := setupRuntime(t, mode, nil, "")
			result := h.exec(t, ptcruntime.PtcRunRequest{Program: consoleCompletion(mode, "42"), DiscardCompletion: false})
			if result.Error != nil || !result.HasValue || result.Value != 42.0 {
				t.Fatalf("%+v %v %v", result.Error, result.HasValue, result.Value)
			}
		})
	}
}

// encodeModuleSource percent-encodes a module body for a data: specifier.
func encodeModuleSource(source string) string {
	var out strings.Builder
	for _, char := range []byte(source) {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9') ||
			char == '-' || char == '_' || char == '.' || char == '!' || char == '~' || char == '*' || char == '\'' || char == '(' || char == ')' {
			out.WriteByte(char)
			continue
		}
		out.WriteString("%")
		const hex = "0123456789ABCDEF"
		out.WriteByte(hex[char>>4])
		out.WriteByte(hex[char&0x0F])
	}
	return out.String()
}
