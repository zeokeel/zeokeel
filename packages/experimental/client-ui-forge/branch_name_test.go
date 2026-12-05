// Port of DSH packages/experimental/client-ui-forge/tests/branch-name.host.spec.ts.

package clientuiforge

import "testing"

func TestBranchNameProblems(t *testing.T) {
	cases := []struct {
		name    string
		problem BranchNameProblem
	}{
		{"", ProblemEmpty},
		{"a b", ProblemSpace},
		{"a\tb", ProblemSpace},
		{"a\u0085b", ""},
		{"a~b", ProblemCharacter},
		{"a^b", ProblemCharacter},
		{"a:b", ProblemCharacter},
		{"a?b", ProblemCharacter},
		{"a*b", ProblemCharacter},
		{"a[b", ProblemCharacter},
		{`a\b`, ProblemCharacter},
		{"-a", ProblemLeadingDash},
		{"/a", ProblemLeadingSlash},
		{"a/", ProblemTrailingSlash},
		{"a//b", ProblemDoubleSlash},
		{"a..b", ProblemDoubleDot},
		{"a.", ProblemTrailingDot},
		{"@", ProblemAt},
		{"a@{b", ProblemAtBrace},
		{".a/b", ProblemDotSegment},
		{"a/b.lock", ProblemLockSegment},
		{"feature/x-1", ""},
	}
	for _, test := range cases {
		if got := BranchNameProblemOf(test.name); got != test.problem {
			t.Errorf("BranchNameProblemOf(%q) = %q, want %q", test.name, got, test.problem)
		}
	}
}

func TestBranchLabelAndRemoteRef(t *testing.T) {
	if got := BranchLabel("refs/heads/main"); got != "main" {
		t.Fatalf("local label = %q", got)
	}
	if got := BranchLabel("refs/remotes/origin/main"); got != "origin/main" {
		t.Fatalf("remote label = %q", got)
	}
	if got := BranchLabel("v1.0.0"); got != "v1.0.0" {
		t.Fatalf("other revision = %q", got)
	}
	if !IsRemoteRef("refs/remotes/origin/main") || IsRemoteRef("refs/heads/main") || IsRemoteRef("") {
		t.Fatal("IsRemoteRef must only accept full remote-tracking refs")
	}
}
