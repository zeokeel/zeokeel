// Port of DSH packages/session/session-format-catalog/tests/current.spec.ts.

package sessionformatcatalog

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func TestInstalledCurrentRejectsVersionSkew(t *testing.T) {
	header := o(t, `{"version":0,"id":"installed-current","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
	want := `installed Session format is v4, got v0`
	if err := ValidateInstalledCurrentSessionHeader(header); err == nil || err.Error() != want {
		t.Fatalf("got %v", err)
	}
	artifact := &sf.Artifact{Header: header, Events: []sf.Event{}}
	if err := ValidateInstalledCurrentSessionArtifact(artifact); err == nil || err.Error() != want {
		t.Fatalf("got %v", err)
	}
}

func TestInstalledCurrentDelegatesToInstalledValidator(t *testing.T) {
	header := o(t, `{"version":4,"id":"installed-current","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
	var calls []int
	saved := ValidateSessionLog
	defer func() { ValidateSessionLog = saved }()
	ValidateSessionLog = func(h sf.Header, events []sf.Event, offset int, projections []SessionMessageProjection) error {
		calls = append(calls, len(events), offset)
		return nil
	}
	if err := ValidateInstalledCurrentSessionHeader(header); err != nil {
		t.Fatal(err)
	}
	artifact := &sf.Artifact{Header: header, InheritedEventCount: 1, Events: []sf.Event{
		o(t, `{"type":"feedback/record","seq":0,"time":1,"data":{}}`),
	}}
	if err := ValidateInstalledCurrentSessionArtifact(artifact); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 4 || calls[0] != 0 || calls[1] != 0 || calls[2] != 1 || calls[3] != 1 {
		t.Fatal(calls)
	}
}

func TestInstalledCurrentAcceptsOnlyCurrentRequestHeaderReasons(t *testing.T) {
	artifact := func(reason string, startsSeries string) *sf.Artifact {
		extra := ""
		if startsSeries != "" {
			extra = `,"startsSeries":` + startsSeries
		}
		return &sf.Artifact{
			Header: o(t, `{"version":4,"id":"installed-current","createdAt":1,"isSeeded":false,"delegationDepth":0}`),
			Events: []sf.Event{
				o(t, `{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`),
				o(t, `{"type":"request/header","seq":1,"time":2,"data":{"header":{"config":{"provider":"mock","model":"mock"}},"reason":"`+reason+`"`+extra+`}}`),
			},
		}
	}
	if err := ValidateInstalledCurrentSessionArtifact(artifact("fallback", "")); err == nil || !regexp.MustCompile(`request/header.*reason`).MatchString(err.Error()) {
		t.Fatalf("fallback: %v", err)
	}
	if err := ValidateInstalledCurrentSessionArtifact(artifact("initial", "false")); err == nil || !strings.Contains(err.Error(), "startsSeries") {
		t.Fatalf("startsSeries false: %v", err)
	}
	if err := ValidateInstalledCurrentSessionArtifact(artifact("series", "true")); err != nil {
		t.Fatal(err)
	}
}

// Go-only: the 'current' validation path of every DSH-produced v4 golden runs
// the installed @deepseek-ai/dsh-session validator over all events.
func TestCurrentValidationRunsInstalledValidatorOnDSHGoldens(t *testing.T) {
	paths, err := filepath.Glob("testdata/golden/*.current.v4.jsonl")
	if err != nil || len(paths) == 0 {
		t.Fatal("no goldens", err)
	}
	saved := ValidateSessionLog
	defer func() { ValidateSessionLog = saved }()
	validated := 0
	ValidateSessionLog = func(h sf.Header, events []sf.Event, offset int, projections []SessionMessageProjection) error {
		validated += len(events)
		return saved(h, events, offset, projections)
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
		var rows []sf.Value
		for _, line := range lines[1:] {
			rows = append(rows, j(t, line))
		}
		before := validated
		if _, err := restoreAll(t, SessionFormatCatalog, j(t, lines[0]), strictCurrent, rows...); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if validated-before != len(rows) {
			t.Fatalf("%s: validator saw %d of %d events", path, validated-before, len(rows))
		}
	}
}
