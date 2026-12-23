package main

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zeokeel/zeokeel/internal/schema/exec"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

// TestDSLMutationRehearse：检查器放行的模板与变异，首次发布的迁移计划在 PostgreSQL 19 临时 schema 中预演成功，
// 预演后的结构与目标模型一致（ADR-508：过了检查器就能建表）。每个模板 ZK_DSL_FUZZ_DB_N 组变异：夜间全量（ZK_TEST_FULL=1）缺省 6，其余缺省 2。
func TestDSLMutationRehearse(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	d := sharedDeploy(t)
	key := uniqueKey("fz")
	ctx := context.Background()
	newOpsApp(t, d, key, "disabled") // disabled：不参与 doctor 等按 active 应用遍历的测试
	mig, err := pgxpool.New(ctx, d.migratorDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer mig.Close()
	ex := &exec.Executor{Pool: mig, LockConn: func(ctx context.Context) (*pgx.Conn, error) { return pgx.Connect(ctx, d.migratorDSN) },
		LockBackoff: 5 * time.Millisecond}
	n := 2
	if fullTests() {
		n = 6
	}
	if v, err := strconv.Atoi(os.Getenv("ZK_DSL_FUZZ_DB_N")); err == nil {
		n = v
	}
	ran, steps := 0, 0
	defer func() { t.Logf("预演 %d 份放行的 DSL，共执行 %d 个计划步骤", ran, steps) }()
	rehearse := func(label string, src []byte, log []string) {
		l, err := compileLikeRuntime(key, src)
		if errors.Is(err, errRejected) {
			if log == nil {
				t.Errorf("%s：模板被拒绝：%v", label, err)
			}
			return
		}
		if err != nil {
			t.Errorf("%s：过了检查器但运行时失败：%v\n变异：%s", label, err, strings.Join(log, "；"))
			return
		}
		r, err := ex.Rehearse(ctx, exec.RehearseInput{Key: key, Timezone: l.r.App.Application.Spec.Timezone, Cur: physical.Empty(key), Target: l.target, Plan: l.plan})
		if err != nil {
			t.Fatalf("%s：预演: %v", label, err)
		}
		ran, steps = ran+1, steps+len(r.Steps)
		if !r.OK || len(r.Differences) > 0 {
			t.Errorf("%s：过了检查器但建表失败：%s %v\n变异：%s", label, r.Error, r.Differences, strings.Join(log, "；"))
		}
	}
	for _, sd := range fuzzSeeds(t) {
		name, src := sd.name, sd.src
		rehearse(name, src, nil)
		for i := range n {
			seed := uint64(7_000_000 + i)
			m, err := newMutator(src, seed)
			if err != nil {
				t.Fatal(err)
			}
			log := m.mutate(1 + i%3)
			out, err := m.source()
			if err != nil {
				continue
			}
			rehearse(name+" 种子 "+strconv.FormatUint(seed, 10), out, log)
		}
	}
}
