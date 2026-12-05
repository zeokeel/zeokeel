// Port of the `compact configuration and defaults` suite of DSH
// packages/compaction/compaction-basic/tests/compaction-basic.spec.ts.

package compactionbasic

import (
	"strings"
	"testing"
)

func eq(t *testing.T, got, want any) {
	t.Helper()
	if !reflectDeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
}

func TestDefaultsAreLowFriction(t *testing.T) {
	resolved, err := ResolveConfig(BasicCompactionConfig{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, resolved.ThresholdRatio, 0.8)
	eq(t, resolved.HeadroomTokens, 65536)
	eq(t, *resolved.RetainRatio, 0.16)
	eq(t, resolved.MaxTokens, 65536)
	eq(t, resolved.CompactionRetries, 1)
	eq(t, resolved.MaxOverflowRetries, 1)
	eq(t, resolved.Auto, true)
	eq(t, len(resolved.ModelPolicies), 0)
}

func TestSummaryGenerationDefaultsToHeadroomAndKeepsExplicitCaps(t *testing.T) {
	resolved, err := ResolveConfig(BasicCompactionConfig{CompactionPolicyConfig: CompactionPolicyConfig{HeadroomTokens: ptr(4096)}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, resolved.MaxTokens, 4096)
	explicit, err := ResolveConfig(BasicCompactionConfig{CompactionPolicyConfig: CompactionPolicyConfig{
		HeadroomTokens: ptr(4096), MaxTokens: ptr(1000),
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, explicit.MaxTokens, 1000)
}

func TestRejectsAZeroSummaryCapInheritedFromHeadroom(t *testing.T) {
	_, err := ResolveConfig(BasicCompactionConfig{CompactionPolicyConfig: CompactionPolicyConfig{HeadroomTokens: ptr(0)}}, nil)
	if err == nil || !strings.Contains(err.Error(), "must be a positive integer") {
		t.Fatalf("zero headroom: %v", err)
	}
}

func TestResolvesThresholdAndRetentionOverrides(t *testing.T) {
	resolved, err := ResolveConfig(BasicCompactionConfig{CompactionPolicyConfig: CompactionPolicyConfig{
		ThresholdRatio: ptr(0.9), RetainTokens: ptr(2048),
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, resolved.ThresholdRatio, 0.9)
	eq(t, *resolved.RetainTokens, 2048)
	if resolved.RetainRatio != nil {
		t.Fatal("both retention forms resolved")
	}
}

func TestMergesExactModelOverridesAndScalesPerModel(t *testing.T) {
	resolved, err := ResolveConfig(BasicCompactionConfig{
		CompactionPolicyConfig: CompactionPolicyConfig{ThresholdRatio: ptr(0.8), RetainRatio: ptr(0.16), HeadroomTokens: ptr(0), MaxTokens: ptr(8192)},
		ModelPolicies: []ModelCompactPolicyConfig{
			{Provider: "small", Model: "m", CompactionPolicyConfig: CompactionPolicyConfig{ThresholdRatio: ptr(0.5), RetainTokens: ptr(100)}},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	policy := ResolveTargetPolicy(resolved, LlmCallTarget{Provider: "small", Model: "m"})
	eq(t, policy.ThresholdRatio, 0.5)
	eq(t, *policy.RetainTokens, 100)
	inherited := ResolveTargetPolicy(resolved, LlmCallTarget{Provider: "other", Model: "m"})
	eq(t, inherited.ThresholdRatio, 0.8)
	eq(t, *inherited.RetainRatio, 0.16)

	spec, err := ResolveCompactSpec(policy, 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, spec.ThresholdTokens, 500)
	eq(t, spec.RetainTokens, 100)
	wide, err := ResolveCompactSpec(inherited, 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, wide.ThresholdTokens, 800)
	eq(t, wide.RetainTokens, 160)
}

func TestRejectsHeadroomThatExhaustsCapacity(t *testing.T) {
	policy := ResolvedTargetPolicy{ResolvedPolicyFields: ResolvedPolicyFields{ThresholdRatio: 0.8, HeadroomTokens: 500},
		ResolvedRetention: ResolvedRetention{RetainRatio: ptr(0.16)}, Target: LlmCallTarget{Provider: "p", Model: "m"}}
	_, err := ResolveCompactSpec(policy, 500, 0)
	if err == nil || !strings.Contains(err.Error(), "leaving no pressure budget") {
		t.Fatalf("headroom exhaustion: %v", err)
	}
	policy.HeadroomTokens = 501
	_, err = ResolveCompactSpec(policy, 500, 0)
	if err == nil || !strings.Contains(err.Error(), "leaving no pressure budget") {
		t.Fatalf("headroom exhaustion: %v", err)
	}
}

func TestRejectsRatioRetentionReachingTheHeadroomThreshold(t *testing.T) {
	policy := ResolvedTargetPolicy{ResolvedPolicyFields: ResolvedPolicyFields{ThresholdRatio: 0.5, HeadroomTokens: 0},
		ResolvedRetention: ResolvedRetention{RetainRatio: ptr(0.9)}, Target: LlmCallTarget{Provider: "p", Model: "m"}}
	_, err := ResolveCompactSpec(policy, 1000, 0)
	if err == nil || !strings.Contains(err.Error(), "must be less than threshold tokens") {
		t.Fatalf("retention conflict: %v", err)
	}
}

func TestRejectsAReserveThatLeavesNoMessageBudgetOrIsNotACount(t *testing.T) {
	policy := ResolvedTargetPolicy{ResolvedPolicyFields: ResolvedPolicyFields{ThresholdRatio: 0.8, HeadroomTokens: 0},
		ResolvedRetention: ResolvedRetention{RetainRatio: ptr(0.16)}, Target: LlmCallTarget{Provider: "p", Model: "m"}}
	if _, err := ResolveCompactSpec(policy, 100, 100); err == nil || !strings.Contains(err.Error(), "leaving no message budget") {
		t.Fatalf("no message budget: %v", err)
	}
	if _, err := ResolveCompactSpec(policy, 0, 0); err == nil || !strings.Contains(err.Error(), "contextWindow (0)") {
		t.Fatalf("zero window: %v", err)
	}
	if _, err := ResolveCompactSpec(policy, 1000, -1); err == nil || !strings.Contains(err.Error(), "reservedCompletionTokens (-1)") {
		t.Fatalf("negative reserve: %v", err)
	}
}

func TestInheritsClearsAndReplacesTheSummarizationTargetAsAPair(t *testing.T) {
	clear := ""
	resolved, err := ResolveConfig(BasicCompactionConfig{CompactionPolicyConfig: CompactionPolicyConfig{
		SummarizationProvider: &clear, SummarizationModel: &clear,
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, resolved.SummarizationProvider, "")
	onlyProvider := "p"
	if _, err := ResolveConfig(BasicCompactionConfig{CompactionPolicyConfig: CompactionPolicyConfig{
		SummarizationProvider: &onlyProvider,
	}}, nil); err == nil || !strings.Contains(err.Error(), "must be set together") {
		t.Fatalf("lone provider: %v", err)
	}
	empty, filled := "", "m"
	if _, err := ResolveConfig(BasicCompactionConfig{CompactionPolicyConfig: CompactionPolicyConfig{
		SummarizationProvider: &empty, SummarizationModel: &filled,
	}}, nil); err == nil || !strings.Contains(err.Error(), "must be set together") {
		t.Fatalf("mixed pair: %v", err)
	}
}

func TestValidatesCommonValuesAndPressureInvariants(t *testing.T) {
	cases := []struct {
		config CompactionPolicyConfig
		want   string
	}{
		{CompactionPolicyConfig{ThresholdRatio: ptr(0.0)}, "thresholdRatio (0) must be a number in (0, 1]"},
		{CompactionPolicyConfig{ThresholdRatio: ptr(1.5)}, "thresholdRatio (1.5) must be a number in (0, 1]"},
		{CompactionPolicyConfig{HeadroomTokens: ptr(-1)}, "headroomTokens (-1) must be a non-negative integer"},
		{CompactionPolicyConfig{RetainRatio: ptr(0.0)}, "retainRatio (0) must be a number in (0, 1]"},
		{CompactionPolicyConfig{RetainTokens: ptr(-1)}, "retainTokens (-1) must be a non-negative integer"},
		{CompactionPolicyConfig{RetainRatio: ptr(0.1), RetainTokens: ptr(10)}, "retainRatio and retainTokens are mutually exclusive"},
		{CompactionPolicyConfig{MaxTokens: ptr(0)}, "maxTokens (0) must be a positive integer"},
		{CompactionPolicyConfig{CompactionRetries: ptr(-1)}, "compactionRetries (-1) must be a non-negative integer"},
		{CompactionPolicyConfig{MaxOverflowRetries: ptr(-1)}, "maxOverflowRetries (-1) must be a non-negative integer"},
		{CompactionPolicyConfig{RetainRatio: ptr(0.9), ThresholdRatio: ptr(0.8)}, "must be less than the resolved thresholdRatio"},
	}
	for _, testCase := range cases {
		_, err := ResolveConfig(BasicCompactionConfig{CompactionPolicyConfig: testCase.config}, nil)
		if err == nil || !strings.Contains(err.Error(), testCase.want) {
			t.Fatalf("config %+v: %v", testCase.config, err)
		}
	}
	if _, err := ResolveConfig(BasicCompactionConfig{}, []string{"threshold"}); err == nil ||
		!strings.Contains(err.Error(), `unknown key "threshold"`) {
		t.Fatalf("unknown key: %v", err)
	}
	if _, err := resolveModelPolicies([]ModelCompactPolicyConfig{
		{Provider: "p", Model: "m"}, {Provider: "p", Model: "m"},
	}); err == nil || !strings.Contains(err.Error(), "duplicate model policy for p/m") {
		t.Fatalf("duplicate policy: %v", err)
	}
	if _, err := resolveModelPolicies([]ModelCompactPolicyConfig{{Provider: "", Model: "m"}}); err == nil {
		t.Fatal("empty provider accepted")
	}
}
