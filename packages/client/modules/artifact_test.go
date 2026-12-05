// Go-only test: the released artifact identity DSH hashes into an entry rev.
//
// testdata/dsh/boot-graph.json carries the reference values: DSH computed
// `framedHash("plugin-artifact", [mtimeMs, ctimeMs, size])` from the published
// bundle's stat, and the bundle identity recorded from the same npm install
// (tools/dshfrontend's artifact.json) must reproduce that rev exactly.

package modules

import "testing"

func TestRecordedArtifactIdentityReproducesDSHRevision(t *testing.T) {
	// @deepseek-ai/dsh-api-gateway/lib/client.browser.js in the pinned
	// 0.2.3-alpha.3 npm install: rev 6658b3b6e2ad in
	// testdata/dsh/boot-graph.json.
	baseline := ClientArtifactBaseline{
		Path:     "dist/packages/@deepseek-ai/dsh-api-gateway/lib/client.browser.js",
		Size:     66526,
		MTime:    [2]int64{1796216970, 853877110},
		CTime:    [2]int64{1796217603, 559104654},
		Recorded: true,
	}
	if got, want := artifactRevision(baseline), "6658b3b6e2ad"; got != want {
		t.Fatalf("rev = %s, want %s", got, want)
	}
	// A bundle without a recorded identity keeps a stable content revision.
	content := ClientArtifactBaseline{Path: "x", Digest: "abc", Size: 1}
	if got := artifactRevision(content); got != framedHash("plugin-artifact", []string{"abc", "1"}) {
		t.Fatalf("content rev %s", got)
	}
}

func TestJSMillisMatchesLibuvMilliseconds(t *testing.T) {
	cases := []struct {
		stamp [2]int64
		want  string
	}{
		{[2]int64{1796216970, 853877110}, "1796216970853.8772"},
		{[2]int64{1796217603, 559104654}, "1796217603559.1047"},
		{[2]int64{1700000000, 0}, "1700000000000"},
		{[2]int64{1700000000, 500000000}, "1700000000500"},
	}
	for _, item := range cases {
		if got := jsMillis(item.stamp); got != item.want {
			t.Fatalf("jsMillis(%v) = %s, want %s", item.stamp, got, item.want)
		}
	}
}
