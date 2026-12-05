package skillbadge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/skill/skill"
)

func mount(t *testing.T) (*skill.SkillRegistry, *cordis.Fiber) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(skill.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	registry, _ := cordis.Get(root, skill.Key)
	fiber, err := root.Plugin(Plugin{}, nil)
	if err == nil {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	return registry, fiber
}

func TestRegistersTheBundledBadgeSkill(t *testing.T) {
	registry, _ := mount(t)
	snapshot, err := registry.Snapshot(skill.SkillViewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !snapshot.Complete || len(snapshot.Skills) != 1 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	summary := snapshot.Skills[0]
	if summary.Name != "dsh-badge" || summary.Description != Description || summary.Provider != "dsh-badge" ||
		summary.Source != "bundled" || !summary.Invocation.ModelInvocable || !summary.Invocation.UserInvocable {
		t.Fatalf("summary = %+v", summary)
	}
	definition, err := registry.Get("dsh-badge", skill.SkillViewOptions{})
	if err != nil || definition == nil {
		t.Fatalf("get: %v %v", definition, err)
	}
	want, _ := assets.ReadFile("assets/dsh-badge.md")
	if definition.Content != string(want) || !strings.HasPrefix(definition.Content, "# dsh Badge") {
		t.Fatalf("content = %.80q", definition.Content)
	}
	base := definition.ResourceBase
	if base == nil || base.Kind != "directory" || !strings.HasSuffix(base.Path, string(filepath.Separator)) {
		t.Fatalf("resource base = %+v", base)
	}
	if _, err := os.Stat(filepath.Join(base.Path, "dsh-badge.png")); err != nil {
		t.Fatalf("badge image is not readable from the resource base: %v", err)
	}
}

func TestUnloadRemovesTheMaterializedAssets(t *testing.T) {
	registry, fiber := mount(t)
	definition, err := registry.Get("dsh-badge", skill.SkillViewOptions{})
	if err != nil || definition == nil {
		t.Fatal(err)
	}
	dir := definition.ResourceBase.Path
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("assets survived unload: %v", err)
	}
}

func TestPackagedAssetsMatchThePublishedPackage(t *testing.T) {
	published := filepath.Join("..", "..", "..", "frontend", "node_modules", "@deepseek-ai", "dsh-skill-badge", "assets")
	if _, err := os.Stat(published); err != nil {
		t.Skipf("published DSH packages are not installed: %v", err)
	}
	for _, name := range []string{"dsh-badge.md", "dsh-badge.png"} {
		want, err := os.ReadFile(filepath.Join(published, name))
		if err != nil {
			t.Fatal(err)
		}
		got, _ := assets.ReadFile("assets/" + name)
		if string(got) != string(want) {
			t.Fatalf("%s differs from the published asset", name)
		}
	}
}
