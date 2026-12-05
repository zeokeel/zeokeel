// Go-only tests for the `@file` grammar (DSH has no grammar spec; the cases
// follow the documented contract) and a port of tests/service.spec.ts.

package filereference

import (
	"context"
	"reflect"
	"testing"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
)

func TestActiveAtToken(t *testing.T) {
	for _, tc := range []struct {
		line string
		col  int
		want *ActiveAtToken
	}{
		{"see @src/ma", 11, &ActiveAtToken{Prefix: "@src/ma", Query: "src/ma"}},
		{"@", 1, &ActiveAtToken{Prefix: "@", Query: ""}},
		{`open @"my dir/fi`, 16, &ActiveAtToken{Prefix: `@"my dir/fi`, Query: "my dir/fi", Quoted: true}},
		{"mail me@example.com", 19, nil},
		{"see @src/main.go later", 7, &ActiveAtToken{Prefix: "@sr", Query: "sr"}},
		{"see @src done", 13, nil},
		{"界 @a", 4, &ActiveAtToken{Prefix: "@a", Query: "a"}},
		{"x　@y", 4, &ActiveAtToken{Prefix: "@y", Query: "y"}},
	} {
		if got := ActiveAtTokenAt(tc.line, tc.col); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q@%d = %+v, want %+v", tc.line, tc.col, got, tc.want)
		}
	}
}

func TestFormatFileMention(t *testing.T) {
	for _, tc := range []struct {
		candidate FileReferenceCandidate
		preserve  bool
		want      string
		ok        bool
	}{
		{FileReferenceCandidate{"src/main.go", KindFile}, false, "@src/main.go", true},
		{FileReferenceCandidate{"src", KindDirectory}, false, "@src/", true},
		{FileReferenceCandidate{"my dir", KindDirectory}, false, `@"my dir/`, true},
		{FileReferenceCandidate{"my file.txt", KindFile}, false, `@"my file.txt"`, true},
		{FileReferenceCandidate{"plain", KindFile}, true, `@"plain"`, true},
		{FileReferenceCandidate{`bad"name`, KindFile}, false, "", false},
		{FileReferenceCandidate{"bad\x01", KindFile}, false, "", false},
		{FileReferenceCandidate{"bad\u0085", KindFile}, false, "", false},
	} {
		got, ok := FormatFileMention(tc.candidate, tc.preserve)
		if got != tc.want || ok != tc.ok {
			t.Errorf("%+v = %q %v", tc.candidate, got, ok)
		}
	}
}

type stubProvider struct {
	candidates []FileReferenceCandidate
	calls      []string
}

func (s *stubProvider) List(_ context.Context, agent coreagent.Agent, query string) ([]FileReferenceCandidate, error) {
	s.calls = append(s.calls, query)
	return s.candidates, nil
}

func TestServiceContract(t *testing.T) {
	candidates := []FileReferenceCandidate{{Path: "src", Kind: KindDirectory}}
	stub := &stubProvider{candidates: candidates}
	var service FileReferenceService = stub
	got, err := service.List(context.Background(), nil, "sr")
	if err != nil || !reflect.DeepEqual(got, candidates) || !reflect.DeepEqual(stub.calls, []string{"sr"}) {
		t.Fatal(got, err, stub.calls)
	}
}
