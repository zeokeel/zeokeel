// Port of DSH packages/boot/config-editor's write-back ordering: the profile
// patch keeps the member order the layers were written with, because DSH's
// writer serialises the object it was handed and a JavaScript object keeps its
// own key order (D12).

package configeditor

import (
	"strings"
	"testing"
)

// A config whose members are deliberately NOT in schema order: the written
// patch must keep `second` before `first`, and keep the edit.
func TestWriteBackKeepsMemberOrderOfTheLayers(t *testing.T) {
	patch := "- insert:\n" +
		"- id: base\n  name: cordis:probe\n  config:\n    second: 2\n    first: 1\n"
	f := editorProfile(t, fixtureOptions{bundle: baseBundle(), patch: &patch})
	must(t, f.editor.Edit(f.row("base"), func(current, _ map[string]any) map[string]any {
		current["second"] = 5.0
		return current
	}))
	text := f.read()
	second := strings.Index(text, "second:")
	first := strings.Index(text, "first:")
	if second < 0 || first < 0 {
		t.Fatalf("patch lost a config member: %s", text)
	}
	if second > first {
		t.Fatalf("write-back sorted the config members: %s", text)
	}
	if !strings.Contains(text, "second: 5") {
		t.Fatalf("write-back lost the edit: %s", text)
	}
}
