package store

import (
	"bytes"
	"context"
	"errors"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestRepositories(t *testing.T) {
	d := newDeployment(t)
	ctx := context.Background()
	rt := newPool(t, d.runtimeDSN)
	inPlatform := func(fn func(ctx context.Context, tx pgx.Tx) error) {
		t.Helper()
		if err := InTx(ctx, rt, TxOptions{Role: RolePlatformRW, Session: Session{UserID: d.res.AdminUserID}}, fn); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)

	t.Run("setting", func(t *testing.T) {
		inPlatform(func(ctx context.Context, tx pgx.Tx) error {
			if err := PutSetting(ctx, tx, "site.name", "测试站点", d.res.AdminUserID, now); err != nil {
				return err
			}
			if err := PutSetting(ctx, tx, "site.name", "新名称", "", now); err != nil {
				return err
			}
			s, err := GetSettingString(ctx, tx, "site.name")
			if err != nil || s != "新名称" {
				t.Errorf("site.name = %q %v", s, err)
			}
			for _, k := range []string{SettingAPIGroup, SettingDeploymentID} {
				if err := PutSetting(ctx, tx, k, "x", "", now); !errors.Is(err, ErrReadOnlySetting) {
					t.Errorf("%s 应只读, got %v", k, err)
				}
			}
			if _, err := GetSetting(ctx, tx, "missing"); !errors.Is(err, ErrNotFound) {
				t.Errorf("缺失键应 ErrNotFound, got %v", err)
			}
			all, err := ListSettings(ctx, tx)
			if err != nil || len(all) < 4 {
				t.Errorf("ListSettings = %v %v", all, err)
			}
			return nil
		})
	})

	t.Run("instance", func(t *testing.T) {
		const id = "0193b2c4-0000-7000-8000-0000000000e1"
		limits := PoolLimitsFor(PoolSizes{}, 4, true)
		inPlatform(func(ctx context.Context, tx pgx.Tx) error {
			if err := RegisterInstance(ctx, tx, Instance{ID: id, Hostname: "h1", Version: "0.1.0", Roles: []string{"api", "worker"},
				Pools: limits, StartedAt: now}); err != nil {
				return err
			}
			if err := HeartbeatInstance(ctx, tx, id, now.Add(10*time.Second)); err != nil {
				return err
			}
			if err := SetInstanceLoaded(ctx, tx, id, "crm", 42); err != nil {
				return err
			}
			if err := SetInstanceLoaded(ctx, tx, id, "oa", -1); err != nil {
				return err
			}
			list, err := ListInstances(ctx, tx)
			if err != nil {
				return err
			}
			if len(list) != 1 || list[0].Pools != limits || !list[0].LastSeen.Equal(now.Add(10*time.Second)) ||
				list[0].Loaded["crm"] != 42 || list[0].Loaded["oa"] != -1 || !slices.Equal(list[0].Roles, []string{"api", "worker"}) {
				t.Errorf("实例 = %+v", list)
			}
			if err := HeartbeatInstance(ctx, tx, "0193b2c4-0000-7000-8000-0000000000e9", now); !errors.Is(err, ErrNotFound) {
				t.Errorf("未登记实例心跳应 ErrNotFound, got %v", err)
			}
			if err := DeleteInstance(ctx, tx, id); err != nil {
				return err
			}
			list, _ = ListInstances(ctx, tx)
			if len(list) != 0 {
				t.Error("DeleteInstance 未删除")
			}
			return nil
		})
	})

	t.Run("user", func(t *testing.T) {
		inPlatform(func(ctx context.Context, tx pgx.Tx) error {
			if _, err := GetUser(ctx, tx, "0193b2c4-0000-7000-8000-0000000000ff"); !errors.Is(err, ErrNotFound) {
				t.Errorf("不存在的用户应 ErrNotFound, got %v", err)
			}
			u, err := GetUser(ctx, tx, SystemUserID)
			if err != nil || u.Locale != "zh-CN" || u.Timezone != "Asia/Shanghai" || u.DisplayName != "系统" {
				t.Errorf("system = %+v %v", u, err)
			}
			return nil
		})
	})

	t.Run("data_key", func(t *testing.T) {
		inPlatform(func(ctx context.Context, tx pgx.Tx) error {
			if err := InsertDataKey(ctx, tx, DataKey{ID: "dek_idp", Purpose: "idp", Ciphertext: []byte{1, 2}, KEKVersion: 1}); err != nil {
				return err
			}
			if err := RewrapDataKey(ctx, tx, "dek_idp", []byte{3, 4}, 2); err != nil {
				return err
			}
			if err := RewrapDataKey(ctx, tx, "dek_none", nil, 2); !errors.Is(err, ErrNotFound) {
				t.Errorf("应 ErrNotFound, got %v", err)
			}
			keys, err := ListDataKeys(ctx, tx)
			if err != nil {
				return err
			}
			i := slices.IndexFunc(keys, func(k DataKey) bool { return k.ID == "dek_idp" })
			if i < 0 || keys[i].KEKVersion != 2 || !bytes.Equal(keys[i].Ciphertext, []byte{3, 4}) {
				t.Errorf("data_key = %+v", keys)
			}
			return nil
		})
	})
}

func TestPoolsAndNotify(t *testing.T) {
	d := newDeployment(t)
	ctx := context.Background()
	pools, err := OpenPools(ctx, PoolConfig{
		RuntimeURL: withUser(t, d.superDSN, RoleRuntime, "", d.db), RuntimePassword: d.res.RuntimePassword,
		MigratorURL: withUser(t, d.superDSN, RoleMigrator, "", d.db), MigratorPassword: d.res.MigratorPassword,
		InstanceID: "inst-a", NumCPU: runtime.NumCPU(), Worker: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer pools.Close()

	t.Run("各池登录角色与 application_name", func(t *testing.T) {
		cases := map[PoolName]struct {
			q    DBTX
			user string
		}{
			PoolRuntime: {pools.Runtime, RoleRuntime}, PoolWorker: {pools.Worker, RoleRuntime}, PoolMigrator: {pools.Migrator, RoleMigrator},
		}
		for name, c := range cases {
			var user, app string
			if err := c.q.QueryRow(ctx, `SELECT current_user, current_setting('application_name')`).Scan(&user, &app); err != nil {
				t.Fatal(err)
			}
			if user != c.user || app != "zeokeel/inst-a/"+string(name) {
				t.Errorf("%s: user=%s app=%s", name, user, app)
			}
		}
		lock, err := pools.ConnectMigratorLock(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close(ctx)
		var app string
		_ = lock.QueryRow(ctx, `SELECT current_setting('application_name')`).Scan(&app)
		if app != "zeokeel/inst-a/migrator_lock" {
			t.Errorf("migrator-lock application_name = %s", app)
		}
		pools.ResetDescribeCache()
		bin, _ := PlatformMigrations()
		if err := VerifyStartup(ctx, pools.Runtime, bin); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("独立锁连接超过名额时排队", func(t *testing.T) {
		for _, c := range []struct {
			name    string
			connect func(context.Context) (*pgx.Conn, error)
			other   func(context.Context) (*pgx.Conn, error)
			n       int
		}{
			{"迁移锁", pools.ConnectMigratorLock, pools.ConnectTestEnvLock, MigrationLockSlots},
			{"测试环境锁", pools.ConnectTestEnvLock, pools.ConnectMigratorLock, TestEnvLockSlots},
		} {
			t.Run(c.name, func(t *testing.T) {
				var held []*pgx.Conn
				for range c.n {
					conn, err := c.connect(ctx)
					if err != nil {
						t.Fatal(err)
					}
					held = append(held, conn)
				}
				defer func() {
					for _, h := range held {
						h.Close(ctx)
					}
				}()
				short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
				defer cancel()
				if conn, err := c.connect(short); !errors.Is(err, context.DeadlineExceeded) {
					if conn != nil {
						conn.Close(ctx)
					}
					t.Fatalf("名额用尽时应排队至取消, got %v", err)
				}
				// 另一类锁的名额独立：测试环境操作内部的迁移不会被测试环境锁占满而自锁
				o, err := c.other(ctx)
				if err != nil {
					t.Fatal(err)
				}
				o.Close(ctx)
				got := make(chan error, 1)
				go func() {
					conn, err := c.connect(ctx)
					if err == nil {
						conn.Close(ctx)
					}
					got <- err
				}()
				held[0].Close(ctx) // 关闭连接即归还名额
				held = held[1:]
				select {
				case err := <-got:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(10 * time.Second):
					t.Fatal("归还名额后排队者仍在等待")
				}
			})
		}
	})

	t.Run("LISTEN/NOTIFY 与重连", func(t *testing.T) {
		var mu sync.Mutex
		var got []Notification
		reconnected := make(chan struct{}, 1)
		received := make(chan struct{}, 10)
		l := NewListener(pools.ListenConnConfig(), ListenerHandler{
			OnNotify: func(ctx context.Context, n Notification) {
				mu.Lock()
				got = append(got, n)
				mu.Unlock()
				received <- struct{}{}
			},
			OnReconnect: func(ctx context.Context) { reconnected <- struct{}{} },
		})
		l.minBackoff = 50 * time.Millisecond
		lctx, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		// 测试代码：store 与 internal/run 同为第 5 层，不能 import，此处直接启动。
		go func() { done <- l.Run(lctx) }()
		defer func() {
			cancel()
			if err := <-done; err != nil {
				t.Error(err)
			}
		}()
		waitFor(t, func() bool { return l.DisconnectedFor() == 0 })

		// 事务中发送，提交后送达
		err := InTx(ctx, pools.Runtime, TxOptions{Role: RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
			if err := NotifyEvent(ctx, tx, Event{Type: EventDSLPublished, App: "crm", Snapshot: 42}); err != nil {
				return err
			}
			if err := Notify(ctx, tx, ChannelJobs, "workflow"); err != nil {
				return err
			}
			return Notify(ctx, tx, ChannelOutbox, "crm")
		})
		if err != nil {
			t.Fatal(err)
		}
		for range 3 {
			select {
			case <-received:
			case <-time.After(5 * time.Second):
				t.Fatal("未收到通知")
			}
		}
		mu.Lock()
		want := []Notification{{ChannelEvents, `{"type":"dsl_published","app":"crm","snapshot":42}`}, {ChannelJobs, "workflow"}, {ChannelOutbox, "crm"}}
		if !slices.Equal(got, want) {
			t.Errorf("通知 = %+v", got)
		}
		mu.Unlock()

		// 断开 listen 连接后自动重连并回调 OnReconnect
		super := mustConnect(t, d.superDSN)
		defer super.Close(ctx)
		if _, err := super.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE application_name = 'zeokeel/inst-a/listen'`); err != nil {
			t.Fatal(err)
		}
		select {
		case <-reconnected:
		case <-time.After(10 * time.Second):
			t.Fatal("未重连")
		}
		if err := Notify(ctx, pools.Runtime, ChannelJobs, "default"); err != nil {
			t.Fatal(err)
		}
		select {
		case <-received:
		case <-time.After(5 * time.Second):
			t.Fatal("重连后未收到通知")
		}
	})
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("等待超时")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
