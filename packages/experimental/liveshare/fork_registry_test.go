// Port of DSH's host/fork-registry, fork-policy, fork-ceiling, and
// fork-tool-guard tests.

package liveshare

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/tools"
)

func TestForkRegistryWritesTheDocumentByteForByte(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "forks.json")
	registry := NewForkRegistry(file)
	record := ForkRecord{ChildSessionID: "child-1", ShareID: "share-1", SourceSessionID: "source-1",
		Boundary: 4, Creator: ForkCreator{ProviderID: "p", TenantID: "t", SubjectID: "s"},
		CreatedAt: "2026-01-02T03:04:05.006Z"}
	if err := registry.Record(record); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", info.Mode().Perm())
	}
	content, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "version": 1,
  "forks": [
    {
      "childSessionId": "child-1",
      "shareId": "share-1",
      "sourceSessionId": "source-1",
      "boundary": 4,
      "creator": {
        "providerId": "p",
        "tenantId": "t",
        "subjectId": "s"
      },
      "createdAt": "2026-01-02T03:04:05.006Z"
    }
  ],
  "operations": []
}`
	if string(content) != want {
		t.Fatalf("document = %s", content)
	}
	// A reload reads the same record back.
	reloaded := NewForkRegistry(file)
	found := reloaded.Find("child-1")
	if found == nil || found.Boundary != 4 || found.Creator.SubjectID != "s" {
		t.Fatalf("reloaded = %+v", found)
	}
}

func TestForkRegistryRefusesToRewriteADocumentItCannotRead(t *testing.T) {
	file := filepath.Join(t.TempDir(), "forks.json")
	if err := os.WriteFile(file, []byte(`{"version":2,"forks":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	registry := NewForkRegistry(file)
	// Construction treats the corrupt document as empty…
	if registry.Find("anything") != nil {
		t.Fatal("a corrupt registry produced a record")
	}
	// …and a write refuses instead of replacing content it could not read.
	if err := registry.Record(ForkRecord{ChildSessionID: "child", ShareID: "share", SourceSessionID: "source",
		CreatedAt: "now"}); err == nil {
		t.Fatal("the write replaced a document it could not read")
	}
	content, _ := os.ReadFile(file)
	if string(content) != `{"version":2,"forks":[]}` {
		t.Fatalf("file = %s", content)
	}
}

func TestForkRegistryGatesPromptsPerChild(t *testing.T) {
	registry := NewForkRegistry(filepath.Join(t.TempDir(), "forks.json"))
	creator := ForkCreator{ProviderID: "p", TenantID: "t", SubjectID: "s"}
	if err := registry.Record(ForkRecord{ChildSessionID: "child-1", ShareID: "share-1", SourceSessionID: "source-1",
		CreatedAt: "now", Creator: creator}); err != nil {
		t.Fatal(err)
	}
	// A child with no installed limit is refused for its creator.
	decision := registry.AllowsPrompt("child-1", creator)
	if decision.OK || decision.Code != ForkPromptRefusalCeilingUninstalled {
		t.Fatalf("uninstalled = %+v", decision)
	}
	// Another viewer is refused by name, whatever its limit.
	other := ForkCreator{ProviderID: "p", TenantID: "t", SubjectID: "other"}
	if decision := registry.AllowsPrompt("child-1", other); decision.Code != ForkPromptRefusalViewerMismatch {
		t.Fatalf("mismatch = %+v", decision)
	}
	if decision := registry.AllowsPrompt("unknown", creator); decision.Code != ForkPromptRefusalUnknownChild {
		t.Fatalf("unknown = %+v", decision)
	}
	// One child's install does not open a sibling's prompt.
	if err := registry.Record(ForkRecord{ChildSessionID: "child-2", ShareID: "share-1", SourceSessionID: "source-1",
		CreatedAt: "now", Creator: creator}); err != nil {
		t.Fatal(err)
	}
	if !registry.InstallEnforcement("child-1", ReadOnlyForkCeiling()) {
		t.Fatal("a recorded child could not be enforced")
	}
	if registry.InstallEnforcement("never-recorded", ReadOnlyForkCeiling()) {
		t.Fatal("an unknown child was enforced")
	}
	if decision := registry.AllowsPrompt("child-1", creator); !decision.OK {
		t.Fatalf("installed = %+v", decision)
	}
	if decision := registry.AllowsPrompt("child-2", creator); decision.OK {
		t.Fatal("a sibling's install opened this child")
	}
	ceiling := registry.EnforcedCeiling("child-1")
	if ceiling == nil || !ceiling.ReadOnly || len(ceiling.AllowedTools) != len(SharedToolNames(SharedToolTierView)) {
		t.Fatalf("ceiling = %+v", ceiling)
	}
	registry.ReleaseEnforcement("child-1")
	if registry.EnforcementInstalled("child-1") {
		t.Fatal("a released child stayed installed")
	}
}

func TestForkRegistryRevokesWithoutDeleting(t *testing.T) {
	file := filepath.Join(t.TempDir(), "forks.json")
	registry := NewForkRegistry(file)
	creator := ForkCreator{ProviderID: "p", TenantID: "t", SubjectID: "s"}
	if err := registry.Record(ForkRecord{ChildSessionID: "child-1", ShareID: "share-1", SourceSessionID: "source-1",
		CreatedAt: "now", Creator: creator}); err != nil {
		t.Fatal(err)
	}
	if err := registry.RevokeShare(context.Background(), "share-1", "2026-02-03T00:00:00.000Z"); err != nil {
		t.Fatal(err)
	}
	record := registry.Find("child-1")
	if record == nil || record.RevokedAt == nil || *record.RevokedAt != "2026-02-03T00:00:00.000Z" {
		t.Fatalf("revoked = %+v", record)
	}
	if decision := registry.AllowsPrompt("child-1", creator); decision.Code != ForkPromptRefusalSourceRevoked {
		t.Fatalf("revoked prompt = %+v", decision)
	}
	// A repeated withdrawal is a no-op; a new child of the same share does not
	// inherit the earlier revocation.
	if err := registry.RevokeShare(context.Background(), "share-1", "2026-02-04T00:00:00.000Z"); err != nil {
		t.Fatal(err)
	}
	if got := *registry.Find("child-1").RevokedAt; got != "2026-02-03T00:00:00.000Z" {
		t.Fatalf("repeated withdrawal changed the timestamp: %s", got)
	}
	if err := registry.Record(ForkRecord{ChildSessionID: "child-2", ShareID: "share-1", SourceSessionID: "source-1",
		CreatedAt: "later", Creator: creator}); err != nil {
		t.Fatal(err)
	}
	if record := registry.Find("child-2"); record.RevokedAt != nil {
		t.Fatalf("a new child inherited the withdrawal: %+v", record)
	}
	if children := registry.ListForShare("share-1"); len(children) != 2 {
		t.Fatalf("children = %+v", children)
	}
	if children := registry.ListForCreator(creator); len(children) != 2 {
		t.Fatalf("creator children = %+v", children)
	}
}

func TestForkRegistryReplaysOneLogicalRequest(t *testing.T) {
	file := filepath.Join(t.TempDir(), "forks.json")
	registry := NewForkRegistry(file)
	// A request is bound to its boundary before any child exists.
	if err := registry.ReserveOperation("key-1", 3); err != nil {
		t.Fatal(err)
	}
	reserved := registry.OperationOf("key-1")
	if reserved == nil || reserved.Boundary != 3 || reserved.ChildSessionID != "" || reserved.Ready {
		t.Fatalf("reserved = %+v", reserved)
	}
	// A reservation is idempotent: the first boundary wins.
	if err := registry.ReserveOperation("key-1", 9); err != nil {
		t.Fatal(err)
	}
	if got := registry.OperationOf("key-1"); got.Boundary != 3 {
		t.Fatalf("reservation = %+v", got)
	}
	if err := registry.RecordOperation(ForkOperation{Key: "key-1", ChildSessionID: "child-1", Boundary: 3, Ready: true,
		Status: 200, Body: map[string]any{"sessionId": "child-1"}}); err != nil {
		t.Fatal(err)
	}
	// The record survives a restart, including the answer to replay.
	reloaded := NewForkRegistry(file)
	operation := reloaded.OperationOf("key-1")
	if operation == nil || operation.ChildSessionID != "child-1" || !operation.Ready || operation.Status != 200 {
		t.Fatalf("reloaded operation = %+v", operation)
	}
	body, _ := operation.Body.(map[string]any)
	if body["sessionId"] != "child-1" {
		t.Fatalf("replayed body = %+v", operation.Body)
	}
}

func TestForkPolicyDecidesInTheDocumentedOrder(t *testing.T) {
	mode := SessionModeView
	expires := "2020-01-01T00:00:00.000Z"
	share := &ForkShareState{ShareID: "share-1", SessionIDs: []string{"source-1"}, AllowsFork: true,
		ViewerAdmitted: true, SessionMode: &mode}
	request := ForkRequest{ShareID: "share-1", SourceSessionID: "source-1", RequestKey: "key"}
	if decision := DecideFork(nil, request, time.Now()); decision.Code != ForkRefusalShareNotFound {
		t.Fatalf("missing = %+v", decision)
	}
	stopped := *share
	stopped.Stopped = true
	if decision := DecideFork(&stopped, request, time.Now()); decision.Code != ForkRefusalShareStopped {
		t.Fatalf("stopped = %+v", decision)
	}
	expired := *share
	expired.ExpiresAt = &expires
	if decision := DecideFork(&expired, request, time.Now()); decision.Code != ForkRefusalShareExpired {
		t.Fatalf("expired = %+v", decision)
	}
	noFork := *share
	noFork.AllowsFork = false
	if decision := DecideFork(&noFork, request, time.Now()); decision.Code != ForkRefusalNotPermitted {
		t.Fatalf("no fork = %+v", decision)
	}
	notAdmitted := *share
	notAdmitted.ViewerAdmitted = false
	if decision := DecideFork(&notAdmitted, request, time.Now()); decision.Code != ForkRefusalViewerNotAuthorized {
		t.Fatalf("not admitted = %+v", decision)
	}
	mismatch := request
	mismatch.SourceSessionID = "other"
	if decision := DecideFork(share, mismatch, time.Now()); decision.Code != ForkRefusalSourceSessionMismatch {
		t.Fatalf("mismatch = %+v", decision)
	}
	boundary := int64(7)
	request.AtSeq = &boundary
	decision := DecideFork(share, request, time.Now())
	if !decision.OK || decision.Boundary != 7 || decision.Ceiling == nil || decision.Ceiling.ReadOnly != true {
		t.Fatalf("allowed = %+v", decision)
	}
	// The write ceiling swaps the two file-mutation tools into the allowed set.
	write := WriteForkCeiling()
	if !containsString(write.AllowedTools, "write") || !containsString(write.AllowedTools, "edit") ||
		containsString(ReadOnlyForkCeiling().AllowedTools, "write") {
		t.Fatalf("write ceiling = %+v", write)
	}
	if containsString(write.DeniedCapabilities, "write") || containsString(write.DeniedCapabilities, "edit") {
		t.Fatalf("write ceiling still denies its own tools: %+v", write)
	}
}

func TestForkToolGuardRefusesWhatTheVerdictDidNotConfirm(t *testing.T) {
	ceiling := ReadOnlyForkCeiling()
	request := ForkToolGuardRequest{ChildSessionID: "child-1", Tool: "read", Paths: []string{"/granted/file"},
		Known: true}
	ports := PickForkToolGuardPorts{ToolIsTrusted: func(string, string) bool { return true },
		AuthorizeReadPath: func(_, path string, _ tools.ToolExecutionToken) bool { return path == "/granted/file" }}
	if decision := DecideForkToolUseOf(&ceiling, request, ports); !decision.OK {
		t.Fatalf("permitted = %+v", decision)
	}
	// A path the host did not authorize is outside the workspace.
	outside := request
	outside.Paths = []string{"/other"}
	if decision := DecideForkToolUseOf(&ceiling, outside, ports); decision.Code != ForkToolRefusalPathOutside {
		t.Fatalf("outside = %+v", decision)
	}
	// An untrusted definition is refused before the path check.
	untrusted := PickForkToolGuardPorts{ToolIsTrusted: func(string, string) bool { return false },
		AuthorizeReadPath: ports.AuthorizeReadPath}
	if decision := DecideForkToolUseOf(&ceiling, request, untrusted); decision.Code != ForkToolRefusalToolNotPermitted {
		t.Fatalf("untrusted = %+v", decision)
	}
	// Unknown paths and an unknown filesystem effect are refused, never read as
	// "no paths".
	unknown := request
	unknown.Known = false
	if decision := DecideForkToolUseOf(&ceiling, unknown, ports); decision.Code != ForkToolRefusalPathsUnknown {
		t.Fatalf("unknown = %+v", decision)
	}
	empty := request
	empty.Paths = []string{}
	if decision := DecideForkToolUseOf(&ceiling, empty, ports); decision.Code != ForkToolRefusalPathsUnknown {
		t.Fatalf("empty = %+v", decision)
	}
	// A tool the ceiling denies is refused before anything else.
	denied := request
	denied.Tool = "bash"
	if decision := DecideForkToolUseOf(&ceiling, denied, ports); decision.Code != ForkToolRefusalToolNotPermitted {
		t.Fatalf("denied = %+v", decision)
	}
	// A child guard attributes, checks the install, and turns the decision into
	// the recorded error identity.
	enforced := map[string]bool{"child-1": true}
	guard := ForkToolGuard(ForkToolGuardPorts{
		ChildOf:              func(execution ForkToolExecution) string { return "child-1" },
		EnforcementInstalled: func(id string) bool { return enforced[id] },
		ToolIsTrusted:        func(string, string) bool { return true },
		AuthorizeReadPath:    func(_, _ string, _ tools.ToolExecutionToken) bool { return true },
	}, func(string) *ForkCeiling { return &ceiling }, func(ForkToolExecution) SharedToolPaths {
		return SharedToolPaths{Paths: []string{"/granted/file"}, Known: true}
	})
	if denial := guard(ForkToolExecution{Name: "read"}); denial != nil {
		t.Fatalf("guarded read denied: %+v", denial)
	}
	denial := guard(ForkToolExecution{Name: "bash"})
	if denial == nil || denial.Info.Code != ForkDeniedToolNotPermitted {
		t.Fatalf("guarded bash = %+v", denial)
	}
	enforced["child-1"] = false
	denial = guard(ForkToolExecution{Name: "read"})
	if denial == nil || denial.Info.Code != ForkDeniedLimitsUninstalled {
		t.Fatalf("uninstalled guard = %+v", denial)
	}
}

func TestSharedToolSurfaceDescribesCallsAndPaths(t *testing.T) {
	described := DescribeSharedTool("read", map[string]any{"file_path": "/a"})
	if !described.Known || len(described.Paths) != 1 || described.Paths[0] != "/a" {
		t.Fatalf("read = %+v", described)
	}
	if described := DescribeSharedTool("grep", map[string]any{"pattern": "x"}); !described.Known || len(described.Paths) != 0 {
		t.Fatalf("grep default = %+v", described)
	}
	withRoot := WithDefaultSearchRoot(DescribeSharedTool("grep", map[string]any{"pattern": "x"}), "grep", "/workspace")
	if len(withRoot.Paths) != 1 || withRoot.Paths[0] != "/workspace" {
		t.Fatalf("search root = %+v", withRoot)
	}
	if described := DescribeSharedTool("todo_write", map[string]any{}); !described.NoFileEffect {
		t.Fatalf("todo_write = %+v", described)
	}
	if described := DescribeSharedTool("bash", map[string]any{}); described.Known {
		t.Fatalf("bash = %+v", described)
	}
	if described := DescribeSharedTool("read", map[string]any{"file_path": 3}); described.Known {
		t.Fatalf("bad args = %+v", described)
	}
	files := DescribeSharedTool("present", map[string]any{"files": []any{
		map[string]any{"path": "/a"}, map[string]any{"path": "/b"}}})
	if len(files.Paths) != 2 || files.Paths[1] != "/b" {
		t.Fatalf("present = %+v", files)
	}
	if edit, ok := SharedEditArgumentsOf(map[string]any{"file_path": "/a", "old_string": "x", "new_string": "y"}); !ok ||
		edit.FilePath != "/a" || edit.ReplaceAll {
		t.Fatalf("edit = %+v %v", edit, ok)
	}
	if _, ok := SharedEditArgumentsOf(map[string]any{"file_path": "/a", "old_string": "x", "new_string": "x"}); ok {
		t.Fatal("an unchanged edit was accepted")
	}
}

func TestForkLineageValueAndAnswerAnnotation(t *testing.T) {
	lineage := ForkLineageValue("source-1")
	if lineage.Origin != "fork" || lineage.SourceSessionID != "source-1" ||
		!lineage.AuthoredByViewer || !lineage.WorkspaceReadOnly {
		t.Fatalf("lineage = %+v", lineage)
	}
	answer := ViewerAnswer{Status: 200, Body: map[string]any{"result": map[string]any{"ok": true,
		"value": map[string]any{"projections": map[string]any{"asOfSeq": float64(2), "values": map[string]any{}}}}}}
	fork := NewViewerFork(ViewerForkDeps{Lifecycle: NewViewerLifecycle(ViewerReadDeps{})})
	annotated := fork.WithLineageAnswer(answer, lineage)
	body := annotated.Body.(map[string]any)["result"].(map[string]any)["value"].(map[string]any)
	projections := body["projections"].(map[string]any)
	values := projections["values"].(map[string]any)
	if _, ok := values[ForkLineageKey]; !ok {
		t.Fatalf("annotated = %+v", projections)
	}
	encoded, _ := json.Marshal(values[ForkLineageKey])
	if string(encoded) != `{"origin":"fork","sourceSessionId":"source-1","authoredByViewer":true,"workspaceReadOnly":true}` {
		t.Fatalf("lineage wire = %s", encoded)
	}
}
