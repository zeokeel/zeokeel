package e2e

// 多环境发布（ADR-097）在真实二进制上的走查：zeokeel dsl apply 用 API 令牌推送目录（plan-only、--write-ids、
// 发布遇人工确认退出码 3）；回滚到历史版本（之后新增的字段进入回收站）；升级导入（导出包存为已有应用的草稿）。

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/schema/bundle"
)

const m5rDSL = `apiVersion: paas.example.com/v1
kind: Application
metadata: {name: m5r, title: 发布走查}
spec:
  timezone: Asia/Shanghai
  mcp: {stage: write} # API 令牌属于外部通道，写操作需要 MCP 接入阶段允许写
---
apiVersion: paas.example.com/v1
kind: Object
metadata: {name: item, title: 物品}
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 名称}
`

// waitLatestMigration 等待应用最近一次迁移完成。
func (e *env) waitLatestMigration(sid, app string) {
	e.t.Helper()
	migs := items(e.t, e.callOK(sid, app+".migration.list", map[string]any{"limit": 1}))
	require.Len(e.t, migs, 1)
	id := migs[0]["id"].(string)
	e.eventually(90*time.Second, "迁移完成", func() bool {
		_, m := e.call(sid, app+".migration.get", map[string]any{"id": id})
		if m["status"] == "failed" || m["status"] == "aborted" {
			e.t.Fatalf("迁移失败：%v", m)
		}
		return m["status"] == "completed"
	})
}

func TestV2M5Release(t *testing.T) {
	e := setupV2(t, v2Options{})
	e.createApp(e.admin, "m5r", "发布走查", m5rDSL)
	cur := e.callOK(e.admin, "m5r.dsl.get", map[string]any{})
	src, _ := cur["source"].(string)
	require.NotEmpty(t, src)

	t.Run("dsl apply：plan-only、写回稳定 ID、发布遇人工确认退出码 3", func(t *testing.T) {
		e := e.forT(t)
		// 按人授权只收紧（ADR-198）：CLI 用 API 令牌经外部通道调用，无授权时按应用 stage。
		tok := e.callOK(e.admin, "platform.token.create", map[string]any{"name": "CI", "scopes": []string{"app:m5r:admin"}, "expiresInDays": 1})
		token, _ := tok["token"].(string)
		require.NotEmpty(t, token, "%v", tok)
		dir := t.TempDir()
		withNote := strings.TrimRight(src, "\n") + "\n      note: {type: string, title: 备注}\n"
		file := filepath.Join(dir, "app.yaml")
		require.NoError(t, os.WriteFile(file, []byte("# Git 中的应用定义\n"+withNote), 0o644))
		apply := func(extra ...string) (int, string) {
			args := append([]string{"dsl", "apply", dir, "--server", e.base, "--app", "m5r"}, extra...)
			cmd := exec.Command(e.bin, args...)
			cmd.Env = append(os.Environ(), "ZK_TOKEN="+token)
			var out bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &out
			err := cmd.Run()
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				return ee.ExitCode(), out.String()
			}
			require.NoError(t, err)
			return 0, out.String()
		}
		code, out := apply("--plan-only", "--write-ids")
		require.Equal(t, 0, code, out)
		assert.Contains(t, out, "迁移计划")
		b, _ := os.ReadFile(file)
		assert.True(t, strings.HasPrefix(string(b), "# Git 中的应用定义\n"), "注释保留")
		assert.Regexp(t, `note: \{x-zeokeel-id: fld_[0-9A-Z]{26}`, string(b), "新字段的稳定 ID 写回文件")

		code, out = apply("--publish", "--max-risk", "medium")
		require.Equal(t, 3, code, out)
		m := regexp.MustCompile(`/confirm/([0-9a-f-]{36})`).FindStringSubmatch(out)
		require.NotNil(t, m, out)
		res := e.callOK(e.admin, "platform.confirmation.decide", map[string]any{"id": m[1], "decision": "approve"})
		require.Equal(t, "executed", res["status"], "%v", res)
		e.waitLatestMigration(e.admin, "m5r")
		got := e.callOK(e.admin, "m5r.dsl.get", map[string]any{})
		assert.Contains(t, got["source"], "note:")
	})

	t.Run("回滚到历史版本：之后新增的字段进入回收站", func(t *testing.T) {
		e := e.forT(t)
		vs := items(t, e.callOK(e.admin, "m5r.dsl.versions", map[string]any{}))
		require.GreaterOrEqual(t, len(vs), 2)
		prev := vs[1]["versionNo"] // 降序：第二项是上一个版本（没有 note）
		out := e.callOK(e.admin, "m5r.dsl.rollback", map[string]any{"toVersion": prev})
		plan, _ := out["plan"].(map[string]any)
		require.NotNil(t, plan, "%v", out)
		assert.Contains(t, plan["text"], "进入回收站")
		assert.EqualValues(t, 30, out["trashDays"])
		e.confirm(e.admin, "m5r.dsl.publish", map[string]any{"contentHash": plan["contentHash"]})
		e.waitLatestMigration(e.admin, "m5r")
		trash := items(t, e.callOK(e.admin, "m5r.trash.list", map[string]any{}))
		assert.Contains(t, mustJSON(trash), "note")
	})

	t.Run("升级导入：导出包存为已有应用的草稿并给出计划", func(t *testing.T) {
		e := e.forT(t)
		// 回滚后发布版本即最初的版本（src）；在其上增加一个字段，模拟另一个部署导出的新版本
		next := strings.TrimRight(src, "\n") + "\n      size: {type: string, title: 规格}\n"
		next = strings.ReplaceAll(next, "paas.example.com/", "test.example.com/") // 来自另一个部署（组名不同）
		raw, err := bundle.Encode(bundle.New("m5r", "发布走查", "test.example.com", 9, next, time.Now()))
		require.NoError(t, err)
		// 导入是人工确认操作；确认结果只保留标识性字段（第 10.6 节），草稿与计划随后按应用能力读取
		e.confirm(e.admin, "platform.app.import", map[string]any{"targetApp": "m5r", "content": string(raw)})
		plan := e.callOK(e.admin, "m5r.dsl.draft.plan", map[string]any{})
		assert.Contains(t, mustJSON(plan), "size", "%v", plan)
		d := e.callOK(e.admin, "m5r.dsl.draft.get", map[string]any{})
		assert.Contains(t, d["source"], "size:")
		assert.NotContains(t, d["source"], "test.example.com", "组名改写为本部署")
	})
}
