// Port of DSH packages/interaction/action-cards/tests/skills.spec.ts.

package actioncards

import (
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	remoteaccess "github.com/zeokeel/zeokeel/packages/api/remote-access"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
)

func TestListsACardSkillOnlyWhileTheSwitchIsOn(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		root := cordis.Root()
		t.Cleanup(func() { _ = root.DisposeAll() })
		mountAgents(t, root)
		mount(t, root, skill.Plugin{}, nil)
		mount(t, root, remoteaccess.Plugin{}, nil)
		mount(t, root, &Plugin{}, map[string]any{"enabled": enabled})
		cards, _ := cordis.Get(root, Key)
		registry, _ := cordis.Get(root, skill.Key)
		candidate := skill.SkillCandidate{SkillSummary: skill.SkillSummary{Name: "card-skill", Description: "Use card-skill.", Provider: "card-skill-provider", Source: "bundled",
			Invocation: skill.SkillInvocationPolicy{ModelInvocable: true}}, Rank: skill.BUNDLED_SKILL_RANK}
		get := func(c skill.SkillCandidate, _ skill.SkillLookupOptions) (*skill.SkillDefinition, error) {
			return &skill.SkillDefinition{SkillSummary: c.SkillSummary, Content: "Offer the card."}, nil
		}
		disposer, err := registry.RegisterProvider(root, cards.SkillProvider(candidate, get))
		if err != nil {
			t.Fatal(err)
		}
		list, err := registry.List(skill.SkillViewOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if listed := len(list) == 1 && list[0].Name == "card-skill"; listed != enabled {
			t.Fatalf("enabled=%v listed=%v", enabled, listed)
		}
		cards.InvalidateSkills()
		disposer.Dispose()
		if list, _ := registry.List(skill.SkillViewOptions{}); len(list) != 0 {
			t.Fatal(list)
		}
	}
}
