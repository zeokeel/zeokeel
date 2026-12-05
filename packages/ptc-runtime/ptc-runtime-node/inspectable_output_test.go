// Port of DSH packages/ptc-runtime/ptc-runtime-node/tests/inspectable-output.spec.ts:
// host-authored inspection text and host-issued images through
// `PtcInspectableValue`, in every execution mode, on the user's Node.
//
// Go maps cross the control wire with sorted keys (PARITY deviation), so the
// data field order the DSH cases read back is `lines, path, totalLines`.

package ptcruntimenode

import (
	"context"
	"math"
	"reflect"
	"strings"
	"testing"

	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
)

var inspectableModes = []runtimeMode{
	{"per-call", map[string]any{"executionMode": ExecutionPerCall}, false},
	{"persistent-in-memory", map[string]any{"executionMode": ExecutionPersistentInMemory, "replScoped": false}, true},
	{"persistent-in-memory scoped", map[string]any{"executionMode": ExecutionPersistentInMemory, "replScoped": true}, true},
	{"vm-script", map[string]any{"executionMode": ExecutionVMScript}, false},
	{"vm-script persistent", map[string]any{"executionMode": ExecutionVMScript, "scriptPersistence": true}, true},
}

func forEachInspectableMode(t *testing.T, body func(t *testing.T, mode runtimeMode)) {
	t.Helper()
	for _, mode := range inspectableModes {
		mode := mode
		t.Run(mode.name, func(t *testing.T) { body(t, mode) })
	}
}

func inspectableData() map[string]any {
	return map[string]any{
		"path":       "/a.txt",
		"lines":      []any{map[string]any{"number": 1.0, "text": "alpha"}},
		"totalLines": 1.0,
	}
}

const inspectableText = "<path>/a.txt</path>\n1: alpha"

// inspectableBindings is the spec's binding set.
func inspectableBindings() []ptcruntime.PtcBindingNamespace {
	return tools(map[string]ptcruntime.PtcBindingFunction{
		"read": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
			return &ptcruntime.PtcInspectableValue{Value: inspectableData(), Text: inspectableText}, nil
		},
		"list": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
			return &ptcruntime.PtcInspectableValue{Value: []any{1.0, 2.0, 3.0}, Text: "three items\n"}, nil
		},
		"scalar": func(context.Context, any) (ptcruntime.PtcJsonValue, error) { return 42.0, nil },
		"empty": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
			return &ptcruntime.PtcInspectableValue{Value: map[string]any{}, Text: ""}, nil
		},
		"echo": func(_ context.Context, args any) (ptcruntime.PtcJsonValue, error) { return args, nil },
	})
}

func TestInspectableOutputUsesBindingTextAndKeepsData(t *testing.T) {
	program := `
        const result = await tools.read({});
        if (Reflect.ownKeys(result).join() !== 'lines,path,totalLines') throw new Error('unexpected fields');
        if (result.lines[0].text !== 'alpha' || result.totalLines + 2 !== 3) throw new Error('data access failed');
        const echoed = await tools.echo(result);
        if (JSON.stringify(result) !== JSON.stringify(echoed)) throw new Error('data changed');
        inspect(result);
        inspect(await tools.list({}));
        inspect(await tools.scalar({}));
        inspect(await tools.empty({}));
      `
	forEachInspectableMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, "")
		result := h.exec(t, ptcruntime.PtcRunRequest{Program: program, Bindings: inspectableBindings(), DiscardCompletion: true})
		if result.Error != nil {
			t.Fatalf("%+v", result.Error)
		}
		want := []ptcruntime.PtcOutput{
			{Type: "text", Text: inspectableText + "\n"},
			{Type: "text", Text: "three items\n"},
			{Type: "text", Text: "42\n"},
		}
		if !reflect.DeepEqual(result.Output, want) {
			t.Fatalf("%v", result.Output)
		}
	})
}

func TestInspectableOutputKeepsHostIssuedImages(t *testing.T) {
	image := outputImage("/images/selected.png", "sha256:selected", 8, 4)
	forEachInspectableMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, "")
		binding := tools(map[string]ptcruntime.PtcBindingFunction{
			"capture": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
				return &ptcruntime.PtcInspectableValue{Value: map[string]any{"shot": image}, Text: "selected screenshot"}, nil
			},
		})
		result := h.exec(t, ptcruntime.PtcRunRequest{
			Program:           "const result = await tools.capture({}); inspect(result); inspect(result.shot); inspect(result.shot.width);",
			Bindings:          binding,
			DiscardCompletion: true,
		})
		if result.Error != nil {
			t.Fatalf("%+v", result.Error)
		}
		if len(result.Output) != 3 || result.Output[0].Type != "text" || result.Output[0].Text != "selected screenshot\n" ||
			result.Output[1].Type != "image" || result.Output[2].Type != "text" || result.Output[2].Text != "8\n" {
			t.Fatalf("%v", result.Output)
		}
		if result.Output[1].Attachment == nil || string(result.Output[1].Attachment.AttachmentID) != "sha256:selected" {
			t.Fatalf("%+v", result.Output[1].Attachment)
		}
	})
}

func TestInspectableOutputFormatsModifiedCopiedAndNestedData(t *testing.T) {
	program := `
        const result = await tools.read({});
        inspect({ ...result });
        inspect({ result });
        inspect(result.lines);
        result.lines[0].text = 'changed';
        inspect(result);
        result.lines[0].text = 'alpha';
        inspect(result);
        delete result.totalLines;
        inspect(result);
      `
	forEachInspectableMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, "")
		result := h.exec(t, ptcruntime.PtcRunRequest{Program: program, Bindings: inspectableBindings(), DiscardCompletion: true})
		if result.Error != nil {
			t.Fatalf("%+v", result.Error)
		}
		output := texts(result)
		if len(output) != 6 {
			t.Fatalf("%v", output)
		}
		if strings.Contains(strings.Join(output[:4], ""), "<path>") {
			t.Fatalf("%v", output)
		}
		if output[2] != "[ { number: 1, text: 'alpha' } ]\n" {
			t.Fatalf("%q", output[2])
		}
		if !strings.Contains(output[3], "text: 'changed'") {
			t.Fatalf("%q", output[3])
		}
		if output[4] != inspectableText+"\n" {
			t.Fatalf("%q", output[4])
		}
		if strings.Contains(output[5], "totalLines") {
			t.Fatalf("%q", output[5])
		}
	})
}

func TestInspectableOutputFallsBackForAccessorsAndCycles(t *testing.T) {
	program := `
        const result = await tools.read({});
        let reads = 0;
        Object.defineProperty(result, 'totalLines', { enumerable: true, get() { reads++; return 1; } });
        inspect(result);
        inspect(reads);
        delete result.totalLines;
        result.self = result;
        inspect(result);
      `
	forEachInspectableMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, "")
		result := h.exec(t, ptcruntime.PtcRunRequest{Program: program, Bindings: inspectableBindings(), DiscardCompletion: true})
		if result.Error != nil {
			t.Fatalf("%+v", result.Error)
		}
		if !strings.Contains(texts(result)[0], "[Getter]") {
			t.Fatalf("%q", texts(result)[0])
		}
		if texts(result)[1] != "0\n" {
			t.Fatalf("%q", texts(result)[1])
		}
		if !strings.Contains(texts(result)[2], "[Circular *1]") {
			t.Fatalf("%q", texts(result)[2])
		}
	})
}

func TestInspectableOutputDetectsDataChangedByPrototypeReplacement(t *testing.T) {
	program := `
      const result = await tools.read({});
      result.lines[0].text = 'changed';
      const originalPop = Array.prototype.pop;
      try {
        Array.prototype.pop = () => undefined;
        inspect(result);
      } finally {
        Array.prototype.pop = originalPop;
      }
    `
	h := setupRuntime(t, runtimeMode{name: "per-call", config: map[string]any{"executionMode": ExecutionPerCall}}, nil, "")
	result := h.exec(t, ptcruntime.PtcRunRequest{Program: program, Bindings: inspectableBindings(), DiscardCompletion: true})
	if result.Error != nil {
		t.Fatalf("%+v", result.Error)
	}
	output := strings.Join(texts(result), "")
	if !strings.Contains(output, "text: 'changed'") || strings.Contains(output, "<path>") {
		t.Fatalf("%q", output)
	}
}

func TestInspectableOutputRetainsInspectionTextAcrossCalls(t *testing.T) {
	for _, mode := range inspectableModes {
		if !mode.retained {
			continue
		}
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			h := setupRuntime(t, mode, nil, "")
			first := h.exec(t, ptcruntime.PtcRunRequest{Program: `var retained = await tools.read({});`, Bindings: inspectableBindings(), DiscardCompletion: true})
			if first.Error != nil || len(first.Output) != 0 {
				t.Fatalf("%+v %v", first.Error, first.Output)
			}
			second := h.exec(t, ptcruntime.PtcRunRequest{Program: `inspect(retained);`, Bindings: nil, DiscardCompletion: true})
			if second.Error != nil || !reflect.DeepEqual(second.Output, []ptcruntime.PtcOutput{{Type: "text", Text: inspectableText + "\n"}}) {
				t.Fatalf("%+v %v", second.Error, second.Output)
			}
		})
	}
}

func TestInspectableOutputChargesTextOnlyWhenEmitted(t *testing.T) {
	h := setupRuntime(t, runtimeMode{name: "per-call", config: map[string]any{"executionMode": ExecutionPerCall}}, map[string]any{"maxOutputBytes": 64}, "")
	binding := tools(map[string]ptcruntime.PtcBindingFunction{
		"read": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
			return &ptcruntime.PtcInspectableValue{Value: map[string]any{"value": 1.0}, Text: strings.Repeat("€", 100)}, nil
		},
	})
	hidden := h.exec(t, ptcruntime.PtcRunRequest{Program: `await tools.read({});`, Bindings: binding, DiscardCompletion: true})
	if hidden.Error != nil || len(hidden.Output) != 0 {
		t.Fatalf("%+v %v", hidden.Error, hidden.Output)
	}
	shown := h.exec(t, ptcruntime.PtcRunRequest{Program: `inspect(await tools.read({}));`, Bindings: binding, DiscardCompletion: true})
	if shown.Error != nil || !shown.OutputTruncated {
		t.Fatalf("%+v %v", shown.Error, shown.OutputTruncated)
	}
}

func TestInspectableOutputRejectsANonJSONWrappedValue(t *testing.T) {
	h := setupRuntime(t, runtimeMode{name: "per-call", config: map[string]any{"executionMode": ExecutionPerCall}}, nil, "")
	result := h.exec(t, ptcruntime.PtcRunRequest{
		Program: "try { await tools.read({}); } catch (error) { inspect(error.message); }",
		Bindings: tools(map[string]ptcruntime.PtcBindingFunction{
			"read": func(context.Context, any) (ptcruntime.PtcJsonValue, error) {
				return &ptcruntime.PtcInspectableValue{Value: map[string]any{"value": math.Inf(1)}, Text: "hidden invalid data"}, nil
			},
		}),
		DiscardCompletion: true,
	})
	if result.Error != nil {
		t.Fatalf("%+v", result.Error)
	}
	if !reflect.DeepEqual(texts(result), []string{"binding resolution must be lossless JSON\n"}) {
		t.Fatalf("%v", texts(result))
	}
}
