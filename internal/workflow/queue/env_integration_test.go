package queue

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 测试环境的任务（第 4.5.7 节、第 11.9 节）：AppKey 为应用引用 "<key>@test" 时 app_key = key、env = 'test'，
// unique_key 带 "test:" 前缀；读出的任务 Ref() 还原应用引用。
func TestEnqueueTestEnv(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()
	q := testQueue()
	id := mustEnqueue(t, db, NewJob{Queue: q, Kind: "k", AppKey: "crm@test", UniqueKey: "o1:" + q})
	j, err := db.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if j.AppKey != "crm" || j.Env != contract.EnvTest || j.Ref() != "crm@test" || j.UniqueKey != "test:o1:"+q {
		t.Fatalf("job = %+v", j)
	}
	// 同一去重键在两个环境中互不影响
	id2 := mustEnqueue(t, db, NewJob{Queue: q, Kind: "k", AppKey: "crm", UniqueKey: "o1:" + q})
	p, err := db.Get(ctx, id2)
	if err != nil {
		t.Fatal(err)
	}
	if p.AppKey != "crm" || p.Env != contract.EnvProd || p.Ref() != "crm" || p.UniqueKey != "o1:"+q {
		t.Fatalf("job = %+v", p)
	}
	// claim 同样带出环境
	jobs, err := db.Claim(ctx, q, uuid.New(), 10)
	if err != nil || len(jobs) != 2 {
		t.Fatalf("%v %v", jobs, err)
	}
	envs := map[contract.Env]bool{}
	for _, j := range jobs {
		envs[j.Env] = true
	}
	if !envs[contract.EnvTest] || !envs[contract.EnvProd] {
		t.Fatalf("%+v", jobs)
	}
}
