//go:build chaos

package chaos

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	irun "github.com/zeokeel/zeokeel/internal/run"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
)

// 子进程模式：TestMain 发现 childModeEnv 时只执行一次迁移（与 zeokeel serve 中的 migration.run 任务处理器相同的入口），
// 父进程在中途 SIGKILL 它（第 17.1 节 "迁移中途杀进程"）。
const (
	childModeEnv     = "ZEOKEEL_CHAOS_CHILD"
	childRuntimeEnv  = "ZEOKEEL_CHAOS_RUNTIME_DSN"
	childMigratorEnv = "ZEOKEEL_CHAOS_MIGRATOR_DSN"
	childKeyEnv      = "ZEOKEEL_CHAOS_KEY"
	childMigEnv      = "ZEOKEEL_CHAOS_MIGRATION"
)

const seedRows = 20000

func childMain() int {
	ctx := context.Background()
	runtime, err := pgxpool.New(ctx, os.Getenv(childRuntimeEnv))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	migrator, err := pgxpool.New(ctx, os.Getenv(childMigratorEnv))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	svc := newService(runtime, migrator, os.Getenv(childMigratorEnv))
	if err := svc.RunMigration(ctx, os.Getenv(childKeyEnv), os.Getenv(childMigEnv)); err != nil {
		fmt.Fprintln(os.Stderr, "迁移失败：", err)
		return 1
	}
	return 0
}

// startChild 在子进程中执行迁移 id。
func (a *chaosApp) startChild(id string) *exec.Cmd {
	a.t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), childModeEnv+"=migrate", childRuntimeEnv+"="+a.env.RuntimeDSN, childMigratorEnv+"="+a.env.MigratorDSN,
		childKeyEnv+"="+a.key, childMigEnv+"="+id)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		a.t.Fatal(err)
	}
	return cmd
}

// TestReferencePlanCoversSteps：v1 → v2 的计划覆盖主要步骤种类（否则杀进程场景的覆盖面不足）。
func TestReferencePlanCoversSteps(t *testing.T) {
	_, steps := reference(t, seedRows)
	kinds := map[string]bool{}
	for _, s := range steps {
		kinds[s.Kind] = true
	}
	for _, k := range []string{plan.StepTransitionTrigger, plan.StepAddNotNull, plan.StepBackfill, plan.StepValidate, plan.StepCIC, plan.StepRename, plan.StepPublish, plan.StepDropTrigger} {
		if !kinds[k] {
			t.Errorf("计划缺少步骤种类 %s：%v", k, steps)
		}
	}
}

// TestKillMigrationProcess：迁移执行进程在每个步骤开始后（含回填进行中）被 SIGKILL，另一个执行器续跑；
// 续跑后迁移完成、迁移权释放、实际结构与快照一致、数据与不中断时完全相同（第 17.1、17.2 节第 3 条）。
func TestKillMigrationProcess(t *testing.T) {
	want, steps := reference(t, seedRows)
	for _, s := range steps {
		for _, delay := range []time.Duration{0, 150 * time.Millisecond} {
			if delay > 0 && s.Kind != plan.StepBackfill {
				continue
			}
			t.Run(fmt.Sprintf("%02d_%s_%v", s.Seq, s.Kind, delay), func(t *testing.T) {
				a := newChaosApp(t, seedRows)
				id := a.publish(v2)
				cmd := a.startChild(id)
				exited := make(chan error, 1)
				irun.Go(context.Background(), "chaos-child-wait", func(context.Context) error { exited <- cmd.Wait(); return nil }, nil)
				killed := a.killWhenStepStarts(cmd, exited, id, s.Seq, delay)
				if !killed {
					t.Logf("子进程在步骤 %d 开始前已结束", s.Seq)
				}
				a.runToCompletion(id, 2*time.Minute)
				a.assertConsistent(id, want)
			})
		}
	}
}

// killWhenStepStarts 轮询迁移步骤，步骤 seq 离开 pending 状态（再等 delay）后 SIGKILL 子进程；
// 子进程先结束时返回 false。
func (a *chaosApp) killWhenStepStarts(cmd *exec.Cmd, exited <-chan error, id string, seq int, delay time.Duration) bool {
	a.t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		select {
		case <-exited:
			return false
		default:
		}
		m, err := a.svc.GetMigration(context.Background(), a.key, id)
		if err == nil && stepStarted(m.Steps, seq) {
			time.Sleep(delay)
			_ = cmd.Process.Signal(syscall.SIGKILL)
			<-exited
			return true
		}
		time.Sleep(2 * time.Millisecond)
	}
	a.t.Fatal("等待步骤开始超时")
	return false
}

// stepStarted 报告步骤 seq 是否已离开 pending（running、done 或 skipped）。
func stepStarted(steps []schema.Step, seq int) bool {
	for _, s := range steps {
		if s.Seq == seq {
			return s.Status != "pending"
		}
	}
	return false
}
