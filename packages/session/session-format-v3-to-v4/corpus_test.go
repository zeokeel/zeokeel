// Port of DSH packages/session/session-format-v3-to-v4/tests/corpus.spec.ts.
//
// The DSH snapshot corpus files this spec reads are copied under testdata/
// (see testdata/ORIGIN.md); paths below testdata/ mirror DSH's.

package sessionformatv3tov4_test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v4 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

const corpusRoot = "testdata"

func restoreFixture(t *testing.T, path string) *sf.Artifact {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(corpusRoot, path))
	expectNoError(t, err)
	var records []*sf.Object
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		records = append(records, o(line))
	}
	header := records[0]
	records = records[1:]
	if cwd, ok := header.At("cwd").(string); ok && strings.HasPrefix(cwd, "{{cwd}}") {
		abs, err := filepath.Abs("snapshot-cwd")
		expectNoError(t, err)
		header.Set("cwd", abs)
	}
	restore := must(historicalSessionFormatCatalog.CreateRestore(header, strictCurrent))
	for seq, record := range records {
		if data, ok := sf.AsObject(record.At("data")); record.At("type") == "request/header" && ok {
			if requestHeader, ok := sf.AsObject(data.At("header")); ok {
				request := requestHeader.Clone()
				record.Set("data", data.With("header", request))
				if request.At("tools") == "{{tools}}" {
					request.Delete("tools")
				} else if tools, ok := sf.AsArray(request.At("tools")); ok && allStrings(tools) {
					mapped := make([]sf.Value, len(tools))
					for i, name := range tools {
						mapped[i] = sf.NewObject("name", name, "description", "", "parameters", sf.NewObject())
					}
					request.Set("tools", mapped)
				}
			}
		}
		row := record
		if sf.IsUndefined(record.At("seq")) {
			row = row.With("seq", seq)
		}
		if sf.IsUndefined(record.At("time")) {
			row = row.With("time", 0)
		}
		if err := restore.DecodeRow(row); err != nil {
			t.Fatalf("%s row %d: %v", path, seq, err)
		}
	}
	return must(restore.Finish())
}

func allStrings(values []sf.Value) bool {
	for _, v := range values {
		if _, ok := v.(string); !ok {
			return false
		}
	}
	return true
}

func corpusMigrate(parent *sf.Artifact, children []*sf.Artifact) (*sf.Artifact, error) {
	sources := make([]sf.Value, len(children))
	for i, child := range children {
		source, err := v4.HistoricalChildCatalogSource(child)
		if err != nil {
			return nil, err
		}
		sources[i] = source
	}
	return restoreRows(createSessionFormatCatalogWithChildren(sources), physicalHeader(parent.Header), strictCurrent, eventsValue(parent.Events)...)
}

func corpusMigrateEvent(t *testing.T, event sf.Event) sf.Event {
	t.Helper()
	rewritten := must(v4.MapEventMessages(event, func(message *sf.Object) (*sf.Object, error) {
		source, ok := sf.AsObject(message.At("source"))
		if !ok || source.At("kind") != "plugin" {
			return message, nil
		}
		converted, err := v4.RewritePluginSource(source, sf.EventSeq(event), message.At("role"))
		if err != nil {
			return nil, err
		}
		return message.With("source", converted), nil
	}))
	return must(v4.LiftToolResult(rewritten))
}

var corpusName = regexp.MustCompile(`^session(?:\.\d+)?\.v3\.jsonl$`)

type corpusLog struct {
	path     string
	artifact *sf.Artifact
}

func TestCorpus(t *testing.T) {
	t.Run("refuses recorded parent/child clock conflicts and migrates consistent copies including failed startup", func(t *testing.T) {
		var conflicts []string
		pairs, withoutDescriptor := 0, 0
		for _, profile := range []string{"sdk", "session"} {
			base := "snapshots/" + profile
			dirs, err := os.ReadDir(filepath.Join(corpusRoot, base))
			expectNoError(t, err)
			for _, dir := range dirs {
				if !dir.IsDir() {
					continue
				}
				entries, err := os.ReadDir(filepath.Join(corpusRoot, base, dir.Name()))
				expectNoError(t, err)
				var logs []corpusLog
				for _, entry := range entries {
					if corpusName.MatchString(entry.Name()) {
						path := base + "/" + dir.Name() + "/" + entry.Name()
						logs = append(logs, corpusLog{path: path, artifact: restoreFixture(t, path)})
					}
				}
				if len(logs) < 2 {
					continue
				}
				for _, parent := range logs {
					var children []corpusLog
					for _, child := range logs {
						if child.artifact.Header.At("origin") == "subagent" && child.artifact.Header.At("parentSession") == parent.artifact.Header.At("id") {
							children = append(children, child)
						}
					}
					if len(children) == 0 {
						continue
					}
					pairs += len(children)
					var catalogs []sf.Event
					for _, event := range parent.artifact.Events {
						if sf.EventType(event) == "subagent/catalog" && sf.EventSeq(event) >= parent.artifact.InheritedEventCount {
							catalogs = append(catalogs, event)
						}
					}
					aligned := make([]*sf.Artifact, len(children))
					childArtifacts := make([]*sf.Artifact, len(children))
					for i, child := range children {
						var catalog *sf.Object
						for _, event := range catalogs {
							if data, ok := sf.AsObject(event.At("data")); ok && data.At("childId") == child.artifact.Header.At("id") {
								catalog = data
								break
							}
						}
						if catalog == nil {
							t.Fatalf("%s: no parent catalog", child.path)
						}
						createdAt := catalog.At("childCreatedAt")
						if !sf.StrictEqual(createdAt, child.artifact.Header.At("createdAt")) {
							conflicts = append(conflicts, child.path)
						}
						if must(v4.HistoricalChildCatalogSource(child.artifact)).At("descriptorCount") == float64(0) {
							withoutDescriptor++
						}
						// Only this detached control changes a clock; committed generations are immutable rejection evidence.
						aligned[i] = &sf.Artifact{Header: child.artifact.Header.With("createdAt", createdAt), InheritedEventCount: child.artifact.InheritedEventCount, Events: child.artifact.Events}
						childArtifacts[i] = child.artifact
					}
					expectedEvents := make([]sf.Event, len(parent.artifact.Events))
					for i, event := range parent.artifact.Events {
						expectedEvents[i] = corpusMigrateEvent(t, event)
					}
					conflicted := false
					for _, child := range children {
						if slices.Contains(conflicts, child.path) {
							conflicted = true
						}
					}
					if conflicted {
						_, err := corpusMigrate(parent.artifact, childArtifacts)
						if err == nil || !strings.Contains(err.Error(), "conflicts with its parent catalog") {
							t.Fatalf("%s: expected a catalog conflict, got %v", parent.path, err)
						}
					} else {
						got, err := corpusMigrate(parent.artifact, childArtifacts)
						if err != nil {
							t.Fatalf("%s: %v", parent.path, err)
						}
						expectEqual(t, eventsValue(got.Events), eventsValue(expectedEvents))
					}
					got, err := corpusMigrate(parent.artifact, aligned)
					if err != nil {
						t.Fatalf("%s: %v", parent.path, err)
					}
					expectEqual(t, artifactValue(got), artifactValue(&sf.Artifact{
						Header: parent.artifact.Header.With("version", 4), InheritedEventCount: parent.artifact.InheritedEventCount, Events: expectedEvents,
					}))
				}
			}
		}
		if pairs != 25 {
			t.Fatalf("pairs %d", pairs)
		}
		if withoutDescriptor != 1 {
			t.Fatalf("withoutDescriptor %d", withoutDescriptor)
		}
		slices.SortFunc(conflicts, sf.CompareUTF16)
		if !slices.Equal(conflicts, expectedConflicts) {
			t.Fatalf("conflicts\n got: %q\nwant: %q", conflicts, expectedConflicts)
		}
	})
}

var expectedConflicts = []string{
	"snapshots/sdk/subagent-continuable-inheritance/session.1.v3.jsonl",
	"snapshots/sdk/subagent-continuable/session.1.v3.jsonl",
	"snapshots/sdk/subagent-fork-in-process/session.1.v3.jsonl",
	"snapshots/sdk/subagent-list-agents/session.1.v3.jsonl",
	"snapshots/sdk/subagent-mixed/session.1.v3.jsonl",
	"snapshots/sdk/subagent-mixed/session.2.v3.jsonl",
	"snapshots/sdk/subagent-send-message/session.1.v3.jsonl",
	"snapshots/sdk/subagent-spawn-in-process/session.1.v3.jsonl",
	"snapshots/session/advanced-toolchain-runtime/session.1.v3.jsonl",
	"snapshots/session/advanced-toolchain-runtime/session.2.v3.jsonl",
	"snapshots/session/advanced-toolchain/session.1.v3.jsonl",
	"snapshots/session/advanced-toolchain/session.2.v3.jsonl",
	"snapshots/session/ralph-loop/session.1.v3.jsonl",
	"snapshots/session/ralph-loop/session.2.v3.jsonl",
	"snapshots/session/subagent-child-question-rejection/session.1.v3.jsonl",
	"snapshots/session/subagent-depth-two-rejection/session.1.v3.jsonl",
	"snapshots/session/subagent-depth-two-rejection/session.2.v3.jsonl",
	"snapshots/session/subagent-max-tokens-partial/session.1.v3.jsonl",
	"snapshots/session/subagent-parallel/session.1.v3.jsonl",
	"snapshots/session/subagent-parallel/session.2.v3.jsonl",
	"snapshots/session/subagent-published-run-failure/session.1.v3.jsonl",
	"snapshots/session/subagent-spawn-in-process/session.1.v3.jsonl",
	"snapshots/session/subagent-tool-filter/session.1.v3.jsonl",
	"snapshots/session/workflow-run/session.1.v3.jsonl",
}
