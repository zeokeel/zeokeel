package schema_test

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/exec"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

var idLine = regexp.MustCompile(`(?m)(\n\s+id: [a-z]+_[0-9A-Z]{26})|(,? ?x-zeokeel-id: [a-z]+_[0-9A-Z]{26})|(\n\s+x-zeokeel-id: [a-z]+_[0-9A-Z]{26})`)

// templateFor 返回已改写为 key 的模板 DSL（不带稳定 ID，与内置模板相同）。
func templateFor(key string) string {
	src := st.ForKey(st.Join(st.Application, st.Customer), key)
	return idLine.ReplaceAllString(src, "")
}

func launchedAt(t *testing.T, env *storetest.Env, key string) *time.Time {
	t.Helper()
	var at *time.Time
	err := store.InTx(context.Background(), env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT launched_at FROM platform.app WHERE key = $1`, key).Scan(&at)
	})
	if err != nil {
		t.Fatal(err)
	}
	return at
}

// 第 6.19.1 节 stage = draft：正式版只有空白 Application（title = 名称、description = 描述），模板成为草稿；
// launched_at 保持 NULL，首次发布到正式版时设置且幂等（第 6.20.7 节）；总是入队测试环境。
func TestProvision_StageDraft(t *testing.T) {
	var started []string
	env, svc := newService(t, func(d *schema.Deps) {
		d.StartTestEnv = func(_ context.Context, key string, _ uuid.UUID) error {
			started = append(started, key)
			return nil
		}
	})
	ctx := context.Background()
	creator := uuid.Must(uuid.NewV7())
	key := newProvisioningApp(t, env, creator)
	desc := strings.Repeat("需", 1100) + "\"引号\": 冒号"
	p := schema.ProvisionPayload{App: key, CreatedBy: creator, Template: templateFor(key), Stage: schema.StageDraft,
		Name: "销售管理: 测试", Description: desc}
	for i := 0; i < 2; i++ { // 可续跑
		if err := svc.ProvisionWith(ctx, p); err != nil {
			t.Fatalf("第 %d 次: %v", i+1, err)
		}
	}
	cur, err := svc.GetDSL(ctx, key, 0)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(cur.Source, "kind: Object") || !strings.Contains(cur.Source, "销售管理: 测试") {
		t.Fatalf("正式版应只有空白 Application（title = 名称）:\n%s", cur.Source)
	}
	if !strings.Contains(cur.Source, strings.Repeat("需", 1024)) || strings.Contains(cur.Source, strings.Repeat("需", 1025)) {
		t.Fatal("description 应为描述的前 1024 个字符")
	}
	d, err := svc.GetDraft(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(d.Source, "name: customer") || !strings.Contains(d.Source, "name: "+key+"\n") {
		t.Fatalf("草稿应为模板内容:\n%s", d.Source)
	}
	if launchedAt(t, env, key) != nil {
		t.Fatal("构建中应用 launched_at 应为 NULL")
	}
	// 生产中创建任务发布空白版本时同时入队了 migration.run：它在应用变为 active 之后才执行（此时迁移已完成），
	// 不能把创建中的首次发布当作上线。
	ms, err := svc.ListMigrations(ctx, key, 10)
	if err != nil || len(ms) != 1 {
		t.Fatalf("迁移 = %d %v", len(ms), err)
	}
	payload, _ := json.Marshal(exec.Payload{App: key, MigrationID: ms[0].ID})
	if err := svc.HandleMigrationJob(ctx, payload); err != nil {
		t.Fatal(err)
	}
	if launchedAt(t, env, key) != nil {
		t.Fatal("创建任务的首次发布迁移（应用 active 后再次执行）不应置 launched_at")
	}
	if len(started) == 0 || started[0] != key {
		t.Fatalf("stage = draft 应总是创建测试环境: %v", started)
	}

	// 首次发布到正式版：设置 launched_at；再次发布不改变。
	saved, err := svc.SaveDraft(ctx, key, creator, []byte(d.Source))
	if err != nil || !saved.Valid {
		t.Fatalf("草稿: %+v %v", saved, err)
	}
	publish := func(hash string) {
		t.Helper()
		pub, err := svc.Publish(ctx, key, creator, hash)
		if err != nil {
			t.Fatal(err)
		}
		payload, _ := json.Marshal(exec.Payload{App: key, MigrationID: pub.MigrationID})
		if err := svc.HandleMigrationJob(ctx, payload); err != nil {
			t.Fatal(err)
		}
	}
	publish(saved.ContentHash)
	first := launchedAt(t, env, key)
	if first == nil {
		t.Fatal("首次发布后 launched_at 应非空")
	}
	d, _ = svc.GetDSL(ctx, key, 0)
	saved, err = svc.SaveDraft(ctx, key, creator, []byte(strings.Replace(d.Source, "title: 客户\n", "title: 客户档案\n", 1)))
	if err != nil || !saved.Valid {
		t.Fatalf("草稿 2: %+v %v", saved, err)
	}
	publish(saved.ContentHash)
	if again := launchedAt(t, env, key); again == nil || !again.Equal(*first) {
		t.Fatalf("launched_at 应幂等: %v → %v", first, again)
	}
}

// stage = published（默认，v1 行为）：模板直接发布，第 7 步置 launched_at；testEnv 为 false 时不创建测试环境。
func TestProvision_StagePublished(t *testing.T) {
	var started []string
	env, svc := newService(t, func(d *schema.Deps) {
		d.StartTestEnv = func(_ context.Context, key string, _ uuid.UUID) error {
			started = append(started, key)
			return nil
		}
	})
	ctx := context.Background()
	creator := uuid.Must(uuid.NewV7())
	key := newProvisioningApp(t, env, creator)
	if err := svc.ProvisionWith(ctx, schema.ProvisionPayload{App: key, CreatedBy: creator, Template: templateFor(key)}); err != nil {
		t.Fatal(err)
	}
	cur, _ := svc.GetDSL(ctx, key, 0)
	if !strings.Contains(cur.Source, "name: customer") {
		t.Fatal("模板应直接发布")
	}
	if launchedAt(t, env, key) == nil {
		t.Fatal("stage = published 创建完成时 launched_at 应非空")
	}
	if len(started) != 0 {
		t.Fatalf("testEnv = false 不应创建测试环境: %v", started)
	}
	key2 := newProvisioningApp(t, env, creator)
	if err := svc.ProvisionWith(ctx, schema.ProvisionPayload{App: key2, CreatedBy: creator, TestEnv: true}); err != nil {
		t.Fatal(err)
	}
	if len(started) != 1 || started[0] != key2 {
		t.Fatalf("testEnv = true 应创建测试环境: %v", started)
	}
}

// 任务 payload 携带 v2 字段。
func TestEnqueueProvisionPayload(t *testing.T) {
	env, _ := newService(t)
	ctx := context.Background()
	creator := uuid.Must(uuid.NewV7())
	key := newProvisioningApp(t, env, creator)
	var raw []byte
	err := store.InTx(ctx, env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT id FROM platform.app WHERE key = $1`, key).Scan(&id); err != nil {
			return err
		}
		jid, err := schema.EnqueueProvisionWith(ctx, tx, id, schema.ProvisionPayload{App: key, CreatedBy: creator, Stage: schema.StageDraft,
			Name: "N", Description: "D", TestEnv: true, Template: "T"})
		if err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT payload FROM platform.job WHERE id = $1`, jid).Scan(&raw)
	})
	if err != nil {
		t.Fatal(err)
	}
	var p schema.ProvisionPayload
	_ = json.Unmarshal(raw, &p)
	if p.Stage != schema.StageDraft || p.Name != "N" || p.Description != "D" || !p.TestEnv || p.Template != "T" || p.App != key {
		t.Fatalf("payload = %s", raw)
	}
}
