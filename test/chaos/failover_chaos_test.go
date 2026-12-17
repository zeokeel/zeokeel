//go:build chaos

package chaos

import (
	"context"
	"testing"
	"time"

	irun "github.com/zeokeel/zeokeel/internal/run"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
)

// TestPGCrashDuringWrites：持续并发写入时数据库崩溃（SIGKILL）并在 2 秒后以新地址恢复（模拟主备切换）。
// 已确认的写入无丢失、结果未知的事务原子、恢复后写入自动恢复（连接池重建连接）（第 1.5 节 "平台本身不得引入数据丢失路径"）。
func TestPGCrashDuringWrites(t *testing.T) {
	a := newChaosApp(t, 100)
	w := startWriteLoad(a, 6, 3*time.Second)
	time.Sleep(1500 * time.Millisecond)
	crashRestartPG(t, 2*time.Second)
	recovered := time.Now()
	time.Sleep(3 * time.Second)
	w.finish()
	n := w.ackedAfter(recovered)
	w.verify(t)
	if n == 0 {
		t.Fatal("数据库恢复后写入没有恢复")
	}
}

// TestPGCrashDuringMigration：迁移执行到回填、CIC、发布步骤时数据库崩溃并恢复；执行器报错退出后续跑，
// 结果与不中断时一致（结构与快照一致、数据摘要相同、迁移权释放）。
func TestPGCrashDuringMigration(t *testing.T) {
	want, _ := reference(t, seedRows)
	for _, kind := range []string{plan.StepBackfill, plan.StepCIC, plan.StepPublish} {
		t.Run(kind, func(t *testing.T) {
			a := newChaosApp(t, seedRows)
			id := a.publish(v2)
			done := a.runInBackground(id)
			if a.waitStepKind(id, kind, done) {
				crashRestartPG(t, time.Second)
			}
			<-done
			a.runToCompletion(id, 2*time.Minute)
			a.assertConsistent(id, want)
		})
	}
}

// runInBackground 在本进程中执行迁移，返回的通道在执行结束时关闭（错误只记录：故障注入下预期会失败，随后续跑）。
func (a *chaosApp) runInBackground(id string) <-chan struct{} {
	done := make(chan struct{})
	irun.Go(context.Background(), "chaos-migration", func(ctx context.Context) error {
		defer close(done)
		if err := a.svc.RunMigration(ctx, a.key, id); err != nil {
			a.t.Logf("故障注入下迁移执行失败（随后续跑）：%v", err)
		}
		return nil
	}, nil)
	return done
}

// waitStepKind 等待种类为 kind 的第一个步骤开始；迁移先结束时返回 false。
func (a *chaosApp) waitStepKind(id, kind string, done <-chan struct{}) bool {
	a.t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		select {
		case <-done:
			a.t.Logf("迁移在步骤 %s 开始前结束", kind)
			return false
		default:
		}
		m, err := a.svc.GetMigration(context.Background(), a.key, id)
		if err == nil {
			for _, s := range m.Steps {
				if s.Kind == kind && s.Status != "pending" {
					return true
				}
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	a.t.Fatalf("等待步骤 %s 开始超时", kind)
	return false
}
