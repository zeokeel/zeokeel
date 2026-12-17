//go:build chaos

package chaos

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema/plan"
)

// TestNetworkCutDuringMigration：迁移执行到各类步骤时切断应用与数据库之间的全部连接（含 migrator-lock 连接，
// 会话级 advisory lock 随之释放）；执行器报错退出后续跑，结果与不中断时一致。
func TestNetworkCutDuringMigration(t *testing.T) {
	want, _ := reference(t, seedRows)
	for _, kind := range []string{plan.StepTransitionTrigger, plan.StepBackfill, plan.StepValidate, plan.StepCIC, plan.StepRename, plan.StepPublish} {
		t.Run(kind, func(t *testing.T) {
			a := newChaosApp(t, seedRows)
			id := a.publish(v2)
			done := a.runInBackground(id)
			if a.waitStepKind(id, kind, done) {
				t.Logf("切断 %d 个连接", pgProxy.CutAll())
			}
			<-done
			a.runToCompletion(id, 2*time.Minute)
			a.assertConsistent(id, want)
		})
	}
}

// TestNetworkLatencyAndCutsDuringWrites：网络延迟 20ms 下持续写入，期间三次切断全部连接；
// 已确认的写入无丢失、失败的事务原子，切断后写入自动恢复。
func TestNetworkLatencyAndCutsDuringWrites(t *testing.T) {
	a := newChaosApp(t, 100)
	pgProxy.SetLatency(20 * time.Millisecond)
	defer pgProxy.SetLatency(0)
	w := startWriteLoad(a, 6, 5*time.Second)
	var last time.Time
	for i := 0; i < 3; i++ {
		time.Sleep(time.Second)
		pgProxy.CutAll()
		last = time.Now()
	}
	time.Sleep(2 * time.Second)
	w.finish()
	n := w.ackedAfter(last)
	w.verify(t)
	if n == 0 {
		t.Fatal("切断连接后写入没有恢复")
	}
}

// TestNetworkStallDuringWrites：网络分区（连接不断开、数据不转发）持续 3 秒，期间的事务因超时失败；
// 分区恢复后，被放弃的事务全部回滚（不残留锁或部分数据），写入与 DDL（迁移）都能继续。
func TestNetworkStallDuringWrites(t *testing.T) {
	want, _ := reference(t, seedRows)
	a := newChaosApp(t, seedRows)
	w := startWriteLoad(a, 4, time.Second)
	time.Sleep(500 * time.Millisecond)
	pgProxy.SetStalled(true)
	time.Sleep(3 * time.Second)
	pgProxy.SetStalled(false)
	healed := time.Now()
	time.Sleep(2 * time.Second)
	w.finish()
	n := w.ackedAfter(healed)
	w.verify(t)
	if n == 0 {
		t.Fatal("分区恢复后写入没有恢复")
	}
	// 写入者的数据不属于参考摘要：删除后执行迁移，确认没有残留的锁阻塞 DDL，且结果与参考一致。
	retry(t, 30*time.Second, func() error {
		return a.owner(func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM `+a.names.Schema+`.customer WHERE name LIKE 'w-%'`)
			return err
		})
	})
	id := a.publish(v2)
	a.runToCompletion(id, time.Minute)
	a.assertConsistent(id, want)
}
