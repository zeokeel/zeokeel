// Go-only tests for the comment-keeping patch document (patch_document.go).

package configeditor

import "testing"

func TestPatchDocumentRoundTripsUntouchedText(t *testing.T) {
	text := "# header\n\n- id: a   # inline\n  config: { x: 1 }\n\n# about b\n- id: b\n  config:\n    # inner\n    y: 'q'\n\n# trailing\n"
	document, err := parsePatchDocument(text)
	must(t, err)
	if got := document.String(); got != text {
		t.Fatalf("%q", got)
	}
}

func TestPatchDocumentRendersEditedItemWithJsTag(t *testing.T) {
	document, err := parsePatchDocument("- id: a\n  config:\n    when: !!js process.platform\n- id: b\n")
	must(t, err)
	m, _ := mapOf(document.items[0].model)
	m.Set("name", createNode("cordis:probe"))
	document.items[0].dirty = true
	expectText(t, document.String(), "- id: a\n  config:\n    when: !!js process.platform\n  name: cordis:probe\n- id: b\n")
}

func TestPatchDocumentFlowRootBecomesBlock(t *testing.T) {
	document, err := parsePatchDocument("# h\n[{ id: a, disabled: true }]\n")
	must(t, err)
	document.add(createNode(orderedMap{{"id", "b"}, {"config", map[string]any{"n": 1.5, "list": []any{"x"}}}}))
	expectText(t, document.String(), "# h\n- { id: a, disabled: true }\n- id: b\n  config:\n    list:\n      - x\n    n: 1.5\n")
}

func TestPatchDocumentRefusesNonSequence(t *testing.T) {
	for _, text := range []string{"", "# only\n", "a: 1\n"} {
		if _, err := parsePatchDocument(text); err == nil || err.Error() != "Profile patch must be a YAML sequence" {
			t.Fatalf("%q: %v", text, err)
		}
	}
}
