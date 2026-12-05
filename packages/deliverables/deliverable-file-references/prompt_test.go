// Port of DSH packages/deliverables/deliverable-file-references/tests/prompt.spec.ts.

package deliverablefilereferences

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

func section(t *testing.T, prompt *systemprompt.SystemPrompt) *systemprompt.AssembledSection {
	t.Helper()
	assembly, err := prompt.Assemble(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range assembly.Sections {
		if assembly.Sections[i].Name == SectionName {
			return &assembly.Sections[i]
		}
	}
	return nil
}

func TestRegistersGuidanceOnlyWhileMounted(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, plugin := range []cordis.Plugin{session.Plugin{}, sp.Plugin{}} {
		if _, err := root.Plugin(plugin, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := root.Plugin(&systemprompt.Plugin{}, map[string]any{"personaPrefix": ""}); err != nil {
		t.Fatal(err)
	}
	prompt, _ := cordis.Get(root, systemprompt.Key)
	fiber, err := root.Plugin(Plugin{}, nil)
	if err != nil || fiber.Error() != nil {
		t.Fatal(err, fiber.Error())
	}
	found := section(t, prompt)
	if found == nil || found.Text != FileReferencePrompt || found.Order != 9000 {
		t.Fatal(found)
	}
	// Live request pins track current guidance (DSH snapshot sidecars).
	files, _ := filepath.Glob("testdata/*.system-prompt.expected.md")
	if len(files) != 4 {
		t.Fatal(files)
	}
	for _, file := range files {
		data, _ := os.ReadFile(file)
		if !strings.Contains(string(data), found.Text) {
			t.Fatal(file)
		}
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if found := section(t, prompt); found != nil {
		t.Fatal(found)
	}
}
