package schema

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
)

// migration.get 的步骤带 progress（回填 / 备份的 rows、total、done；不含内部游标）、startedAt、finishedAt（第 6 章迁移进度）。
func TestStepOutput(t *testing.T) {
	start, fin := time.Date(2026, 12, 11, 1, 0, 0, 0, time.UTC), time.Date(2026, 12, 11, 1, 5, 0, 0, time.UTC)
	s := toStep(sysdb.Step{Seq: 3, Phase: "online", Kind: "backfill", Status: "done", Attempts: 1, StartedAt: &start, FinishedAt: &fin,
		Progress: json.RawMessage(`{"cursor":"0193a5c0-0000-7000-8000-000000000001","rows":12,"total":40,"done":false}`)})
	b, _ := json.Marshal(s)
	want := `{"seq":3,"phase":"online","kind":"backfill","status":"done","attempts":1,"lastError":null,` +
		`"progress":{"rows":12,"total":40,"done":false},"startedAt":"2026-12-11T01:00:00Z","finishedAt":"2026-12-11T01:05:00Z"}`
	if string(b) != want {
		t.Fatalf("步骤 = %s\n期望 %s", b, want)
	}
	b, _ = json.Marshal(toStep(sysdb.Step{Seq: 1, Phase: "expand", Kind: "add_column", Status: "pending"}))
	if want := `{"seq":1,"phase":"expand","kind":"add_column","status":"pending","attempts":0,"lastError":null,"progress":null,"startedAt":null,"finishedAt":null}`; string(b) != want {
		t.Fatalf("无进度的步骤 = %s", b)
	}
	// 没有 total 的旧进度。
	b, _ = json.Marshal(toStep(sysdb.Step{Progress: json.RawMessage(`{"rows":5,"done":true}`)}).Progress)
	if string(b) != `{"rows":5,"done":true}` {
		t.Fatalf("旧进度 = %s", b)
	}
}
