// Port of the program-output cases of DSH
// packages/ptc-runtime/ptc-runtime-node/tests/output.spec.ts that exercise
// inspected formatting and host-issued image selection, shared by every
// execution mode.

package ptcruntimenode

import (
	"context"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
)

var outputModes = []runtimeMode{
	{"per-call", map[string]any{"executionMode": ExecutionPerCall}, false},
	{"persistent-in-memory", map[string]any{"executionMode": ExecutionPersistentInMemory, "replScoped": false}, true},
	{"persistent-in-memory scoped", map[string]any{"executionMode": ExecutionPersistentInMemory, "replScoped": true}, true},
}

func forEachOutputMode(t *testing.T, body func(t *testing.T, mode runtimeMode)) {
	for _, mode := range outputModes {
		mode := mode
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			body(t, mode)
		})
	}
}

func imageBinding(binding string, image *ptcruntime.PtcImage) []ptcruntime.PtcBindingNamespace {
	return tools(map[string]ptcruntime.PtcBindingFunction{
		binding: func(context.Context, any) (ptcruntime.PtcJsonValue, error) { return image, nil },
	})
}

func outputImage(path, attachmentID string, width, height int) *ptcruntime.PtcImage {
	return ptcruntime.NewPtcImage(path, attachment.ImageAttachmentRef{
		AttachmentID: attachment.AttachmentID(attachmentID), MediaType: "image/png", Bytes: 64, Width: width, Height: height,
	})
}

func blockTypes(result ptcruntime.PtcRunResult) []string {
	out := make([]string, len(result.Output))
	for index, block := range result.Output {
		out[index] = block.Type
	}
	return out
}

func attachments(result ptcruntime.PtcRunResult) []string {
	var out []string
	for _, block := range result.Output {
		if block.Type == "image" && block.Attachment != nil {
			out = append(out, string(block.Attachment.AttachmentID))
		}
	}
	return out
}

func TestOutputInspectsEachArgumentIndependently(t *testing.T) {
	forEachOutputMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, "")
		result := h.exec(t, ptcruntime.PtcRunRequest{
			Program:           `inspect("%s %d %j %%", "text", 7, { n: 1 }, [2, 3]);`,
			DiscardCompletion: true,
		})
		if result.Error != nil || !reflect.DeepEqual(texts(result), []string{"%s %d %j %% text 7 { n: 1 } [ 2, 3 ]\n"}) || result.HasValue {
			t.Fatalf("%+v %v", result.Error, texts(result))
		}
	})
}

func TestOutputRevokedProxy(t *testing.T) {
	forEachOutputMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, "")
		result := h.exec(t, ptcruntime.PtcRunRequest{
			Program:           "const revoked = Proxy.revocable({}, {}); revoked.revoke(); inspect('before', revoked.proxy); inspect('after');",
			DiscardCompletion: true,
		})
		if result.Error != nil || !reflect.DeepEqual(texts(result), []string{"before <Revoked Proxy>\n", "after\n"}) {
			t.Fatalf("%+v %v", result.Error, texts(result))
		}
		recovered := h.exec(t, ptcruntime.PtcRunRequest{Program: `inspect("recovered")`, DiscardCompletion: true})
		if recovered.Error != nil || !reflect.DeepEqual(texts(recovered), []string{"recovered\n"}) {
			t.Fatalf("%+v %v", recovered.Error, texts(recovered))
		}
	})
}

func TestOutputPreservesPrecedingTextWhenFormatterThrows(t *testing.T) {
	forEachOutputMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, "")
		result := h.exec(t, ptcruntime.PtcRunRequest{
			Program:           `inspect("before", { [Symbol.for("nodejs.util.inspect.custom")]() { throw new Error("formatter failed") } })`,
			DiscardCompletion: true,
		})
		if result.Error == nil || result.Error.Kind != "exception" || !strings.Contains(result.Error.Message, "formatter failed") ||
			!reflect.DeepEqual(texts(result), []string{"before\n"}) {
			t.Fatalf("%+v %v", result.Error, texts(result))
		}
	})
}

func TestOutputSelectsImagesAmongText(t *testing.T) {
	forEachOutputMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, "")
		before := outputImage("/images/before.png", "sha256:before", 8, 4)
		after := outputImage("/images/after.png", "sha256:after", 16, 8)
		result := h.exec(t, ptcruntime.PtcRunRequest{
			Program: `
const before = await tools.before({});
const after = await tools.after({});
let constructorError;
try { new Image() } catch (error) { constructorError = error.message }
if (constructorError !== "Images are created by image-producing tools") throw new Error("Image construction succeeded");
if (Reflect.ownKeys(before).join() !== "attachmentId,path,width,height") throw new Error("Unexpected Image fields");
if (Reflect.set(before, "attachmentId", "changed")) throw new Error("Image attachment ID must be immutable");
inspect(before instanceof Image, before.attachmentId, before.path, before.width, before.height, Object.isFrozen(before));
inspect("before", { windowId: 23 }, before, "after", [after, { screenshot: before }]);
inspect({ forged: { path: before.path, width: 8, height: 4 } });`,
			Bindings: tools(map[string]ptcruntime.PtcBindingFunction{
				"before": func(context.Context, any) (ptcruntime.PtcJsonValue, error) { return before, nil },
				"after":  func(context.Context, any) (ptcruntime.PtcJsonValue, error) { return after, nil },
			}),
			DiscardCompletion: true,
		})
		if result.Error != nil {
			t.Fatalf("%+v", result.Error)
		}
		if got := blockTypes(result); !reflect.DeepEqual(got, []string{"text", "text", "image", "text", "image", "image", "text"}) {
			t.Fatalf("blocks %v", got)
		}
		if result.Output[0].Text != "true sha256:before /images/before.png 8 4 true\n" {
			t.Fatalf("%q", result.Output[0].Text)
		}
		if result.Output[1].Text != "before { windowId: 23 }\n" {
			t.Fatalf("%q", result.Output[1].Text)
		}
		if result.Output[3].Text == "" || !strings.Contains(result.Output[3].Text, "attachmentId: 'sha256:before'") ||
			!strings.Contains(result.Output[3].Text, "attachmentId: 'sha256:after'") {
			t.Fatalf("%q", result.Output[3].Text)
		}
		if got := attachments(result); !reflect.DeepEqual(got, []string{"sha256:before", "sha256:after", "sha256:before"}) {
			t.Fatalf("images %v", got)
		}
		if last := result.Output[len(result.Output)-1].Text; !strings.Contains(last, "forged:") {
			t.Fatalf("%q", last)
		}
	})
}

func TestOutputKeepsUninspectedImages(t *testing.T) {
	forEachOutputMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, "")
		image := outputImage("/images/selected.png", "sha256:selected", 8, 4)
		quiet := h.exec(t, ptcruntime.PtcRunRequest{Program: `await tools.image({})`, Bindings: imageBinding("image", image), DiscardCompletion: true})
		if quiet.Error != nil || len(quiet.Output) != 0 {
			t.Fatalf("%+v %+v", quiet.Error, quiet.Output)
		}
		failed := h.exec(t, ptcruntime.PtcRunRequest{
			Program:           `inspect(await tools.image({})); throw new Error("after image")`,
			Bindings:          imageBinding("image", image),
			DiscardCompletion: true,
		})
		if failed.Error == nil || failed.Error.Kind != "exception" || !reflect.DeepEqual(attachments(failed), []string{"sha256:selected"}) {
			t.Fatalf("%+v %v", failed.Error, attachments(failed))
		}
	})
}

func TestOutputEmitsImagesInCollections(t *testing.T) {
	forEachOutputMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, "")
		image := outputImage("/images/selected.png", "sha256:selected", 8, 4)
		result := h.exec(t, ptcruntime.PtcRunRequest{
			Program: `
const image = await tools.image({});
const map = new Map([[image, { image }]]);
const set = new Set([image]);
map.set('self', map);
set.add(set);
Object.defineProperty(map, 'forEach', { get() { throw new Error('map getter') } });
Object.defineProperty(set, 'forEach', { get() { throw new Error('set getter') } });
const container = { map, set, [Symbol('image')]: image };
Object.defineProperty(container, 'hidden', { value: image });
inspect(container);
inspect({ get image() { throw new Error('image getter') } });`,
			Bindings:          imageBinding("image", image),
			DiscardCompletion: true,
		})
		if result.Error != nil {
			t.Fatalf("%+v", result.Error)
		}
		if got := blockTypes(result); !reflect.DeepEqual(got, []string{"text", "image", "image", "image", "image", "text"}) {
			t.Fatalf("blocks %v", got)
		}
		if got := attachments(result); len(got) != 4 {
			t.Fatalf("images %v", got)
		}
	})
}

func TestOutputCollectsImagesSelectedByNodeFormatting(t *testing.T) {
	forEachOutputMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, nil, "")
		image := outputImage("/images/selected.png", "sha256:selected", 8, 4)
		result := h.exec(t, ptcruntime.PtcRunRequest{
			Program: `
const image = await tools.image({});
const { inspect: nodeInspect } = await import('node:util');
console.log(image);
inspect(nodeInspect({ image }));
inspect({ image, [nodeInspect.custom]() { return 'summary' } });
inspect({ [nodeInspect.custom]() { return { image } } });`,
			Bindings:          imageBinding("image", image),
			DiscardCompletion: true,
		})
		if result.Error != nil {
			t.Fatalf("%+v", result.Error)
		}
		if got := blockTypes(result); !reflect.DeepEqual(got, []string{"text", "text", "text", "text", "image"}) {
			t.Fatalf("blocks %v", got)
		}
		if result.Output[2].Text != "summary\n" {
			t.Fatalf("%q", result.Output[2].Text)
		}
	})
}

func TestOutputInspectsRetainedImageInLaterProgram(t *testing.T) {
	forEachOutputMode(t, func(t *testing.T, mode runtimeMode) {
		if !mode.retained {
			t.Skip("retained-state formats only")
		}
		h := setupRuntime(t, mode, nil, "")
		image := outputImage("/images/retained.png", "sha256:retained", 8, 4)
		first := h.exec(t, ptcruntime.PtcRunRequest{
			Program:           `var retainedImage = await tools.image({});`,
			Bindings:          imageBinding("image", image),
			DiscardCompletion: true,
		})
		if first.Error != nil || len(first.Output) != 0 {
			t.Fatalf("%+v %+v", first.Error, first.Output)
		}
		second := h.exec(t, ptcruntime.PtcRunRequest{Program: `inspect(retainedImage)`, DiscardCompletion: true})
		if second.Error != nil || !reflect.DeepEqual(attachments(second), []string{"sha256:retained"}) {
			t.Fatalf("%+v %v", second.Error, attachments(second))
		}
	})
}

func TestOutputOverflowRetainsTextAndImagePrefix(t *testing.T) {
	forEachOutputMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, map[string]any{"maxOutputBytes": 256}, "")
		image := outputImage("/images/selected.png", "sha256:selected", 8, 4)
		result := h.exec(t, ptcruntime.PtcRunRequest{
			Program:           `inspect("before", await tools.image({}), "x".repeat(512))`,
			Bindings:          imageBinding("image", image),
			DiscardCompletion: true,
		})
		if result.Error != nil || !result.OutputTruncated {
			t.Fatalf("%+v %v", result.Error, result.OutputTruncated)
		}
		if got := blockTypes(result); len(got) < 3 || got[0] != "text" || got[1] != "image" || got[2] != "text" {
			t.Fatalf("blocks %v", got)
		}
		if result.Output[0].Text != "before\n" || !regexp.MustCompile(`^x+$`).MatchString(result.Output[2].Text) {
			t.Fatalf("%q %q", result.Output[0].Text, result.Output[2].Text)
		}
	})
}

func TestOutputBoundsInspectedImageDescriptors(t *testing.T) {
	forEachOutputMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, map[string]any{"maxOutputBytes": 128}, "")
		name := strings.Repeat("x", 200)
		image := ptcruntime.NewPtcImage("/images/large.png", attachment.ImageAttachmentRef{
			AttachmentID: "sha256:large", MediaType: "image/png", Bytes: 64, Width: 8, Height: 4, Name: &name,
		})
		quiet := h.exec(t, ptcruntime.PtcRunRequest{Program: `await tools.image({})`, Bindings: imageBinding("image", image), DiscardCompletion: true})
		if quiet.Error != nil {
			t.Fatalf("%+v", quiet.Error)
		}
		selected := h.exec(t, ptcruntime.PtcRunRequest{Program: `inspect(await tools.image({}))`, Bindings: imageBinding("image", image), DiscardCompletion: true})
		if selected.Error != nil || !selected.OutputTruncated || len(selected.Output) != 0 {
			t.Fatalf("%+v %+v %v", selected.Error, selected.Output, selected.OutputTruncated)
		}
	})
}

func TestOutputRetainsInspectedPrefixWithinBudget(t *testing.T) {
	forEachOutputMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, map[string]any{"maxOutputBytes": 128}, "")
		result := h.exec(t, ptcruntime.PtcRunRequest{Program: `inspect({ value: "x".repeat(512) })`, DiscardCompletion: true})
		if result.Error != nil || !result.OutputTruncated || len(result.Output) == 0 {
			t.Fatalf("%+v %v %v", result.Error, result.Output, result.OutputTruncated)
		}
		prefix := result.Output[0]
		if prefix.Type != "text" || !regexp.MustCompile(`(?s)^\{\s+value: 'x+`).MatchString(prefix.Text) || len(prefix.Text) >= 128 {
			t.Fatalf("%q", prefix.Text)
		}
	})
}

func TestOutputFinishesActionsAfterOverflow(t *testing.T) {
	forEachOutputMode(t, func(t *testing.T, mode runtimeMode) {
		h := setupRuntime(t, mode, map[string]any{"maxOutputBytes": 64}, "")
		var calls []string
		result := h.exec(t, ptcruntime.PtcRunRequest{
			Program: `var retained = 1; await tools.action("before"); inspect("x".repeat(512)); await tools.action("after"); retained = 42; inspect("omitted");`,
			Bindings: tools(map[string]ptcruntime.PtcBindingFunction{
				"action": func(_ context.Context, args any) (ptcruntime.PtcJsonValue, error) {
					calls = append(calls, args.(string))
					return nil, nil
				},
			}),
			DiscardCompletion: true,
		})
		if result.Error != nil || !result.OutputTruncated || !reflect.DeepEqual(calls, []string{"before", "after"}) ||
			!reflect.DeepEqual(texts(result), []string{strings.Repeat("x", 60)}) {
			t.Fatalf("%+v %v %v", result.Error, calls, texts(result))
		}
		if !mode.retained {
			return
		}
		next := h.exec(t, ptcruntime.PtcRunRequest{Program: `inspect(retained)`, DiscardCompletion: true})
		if next.Error != nil || next.OutputTruncated || !reflect.DeepEqual(texts(next), []string{"42\n"}) {
			t.Fatalf("%+v %v", next.Error, texts(next))
		}
	})
}
