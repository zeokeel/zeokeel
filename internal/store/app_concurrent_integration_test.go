package store_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

// 多个应用（正式版与测试环境）同时执行第 6.19.1 节第 1–3 步与第 6.19.2 节第 4–6 步：GRANT / REVOKE 落在共享对象
// （platform schema、平台表、zeokeel_runtime / zeokeel_migrator 的成员关系）上，PG 对同一对象的并发 ACL 更新报
// "tuple concurrently updated"。存储层须把这些授权串行化，任何并发组合都不失败（ADR-033）。
func TestConcurrentAppStorage(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	ctx := context.Background()
	var refs []string
	run0 := strings.ReplaceAll(uuid.Must(uuid.NewV7()).String()[24:], "-", "")
	for i := range 12 {
		key := fmt.Sprintf("cc%s%d", run0, i) // 共享部署中每次运行唯一
		refs = append(refs, key, store.AppRef(key, contract.EnvTest))
	}
	run := func(what string, fn func(r string) error) {
		var wg sync.WaitGroup
		errs := make(chan error, len(refs))
		start := make(chan struct{})
		for _, r := range refs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if err := fn(r); err != nil {
					errs <- fmt.Errorf("%s %s: %w", what, r, err)
				}
			}()
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Error(err)
		}
	}
	run("创建", func(r string) error {
		if err := store.CreateAppRoles(ctx, env.Migrator, r); err != nil {
			return err
		}
		if err := store.CreateAppSchemas(ctx, env.Migrator, r); err != nil {
			return err
		}
		return store.GrantAppPrivileges(ctx, env.Migrator, r)
	})
	if t.Failed() {
		t.FailNow()
	}
	for _, r := range refs {
		n, _ := store.AppNamesFor(r)
		if err := store.InTx(ctx, env.Runtime, store.TxOptions{Role: n.RWRole, Session: store.SystemSession("t")}, func(context.Context, pgx.Tx) error { return nil }); err != nil {
			t.Errorf("%s：运行时不能切换到 rw：%v", r, err)
		}
	}
	run("删除", func(r string) error {
		if err := store.RevokeAppRuntime(ctx, env.Migrator, r); err != nil {
			return err
		}
		if err := store.DropAppSchemas(ctx, env.Migrator, r); err != nil {
			return err
		}
		return store.DropAppRoles(ctx, env.Migrator, r)
	})
}
