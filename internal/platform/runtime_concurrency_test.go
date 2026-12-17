package platform

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/run"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// 评审 #4：同一会话运行时的两个任务并发执行时，后到任务不得在前一任务执行中途切换会话网络
// （否则会拆掉前者的 veth/nft 并把前者后续流量记到后者名下）。网络接入与执行必须在同一把每运行时锁内。
func TestRuntimeExecSerializesNetworkPerRuntime(t *testing.T) {
	ctx := context.Background()
	e, eng := newRuntimeTestEnv(t, func(st *RuntimeSettings) { st.EgressNetworkMode = "auto" })
	fne := newFakeNetworkEngine(eng, true, "")
	e.svc.SetRuntimeEngine(fne)
	user := e.seedUser(t, uniq("rt-conc"))
	taskA := e.seedRuntimeBridgeTask(t, user, "running", nil, "")
	taskB := e.seedRuntimeBridgeTask(t, user, "running", nil, "")
	rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)

	started := make(chan struct{})
	release := make(chan struct{})
	eng.setExec(func(ctx context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
		if req.Command[0] == "slow" {
			close(started)
			<-release
		}
		now := time.Now()
		return &sandbox.ExecResult{ExitCode: 0, StartedAt: now, EndedAt: now}, nil
	})

	doneA := make(chan error, 1)
	run.Go(ctx, "exec-a", func(ctx context.Context) error {
		_, err := e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, TaskID: &taskA, Actor: &user, Command: []string{"slow"}})
		doneA <- err
		return nil
	}, nil)
	<-started
	doneB := make(chan error, 1)
	run.Go(ctx, "exec-b", func(ctx context.Context) error {
		_, err := e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, TaskID: &taskB, Actor: &user, Command: []string{"fast"}})
		doneB <- err
		return nil
	}, nil)
	time.Sleep(300 * time.Millisecond)
	ensured, _, _, labels := fne.snapshot()
	require.Len(t, ensured, 1, "A 执行中时 B 不应切换会话网络")
	assert.Equal(t, taskA.String(), labels[rt.ID], "A 执行期间出网归属仍应为 A")

	close(release)
	require.NoError(t, <-doneA)
	require.NoError(t, <-doneB)
	ensured, _, _, labels = fne.snapshot()
	require.Len(t, ensured, 2)
	assert.Equal(t, taskB.String(), ensured[1].TaskLabel)
	assert.Equal(t, taskB.String(), labels[rt.ID])
}

// 每运行时执行锁：ctx 取消时放弃等待；锁释放后条目回收（不随运行时数量泄漏）。
func TestRuntimeExecLocks(t *testing.T) {
	l := newRuntimeExecLocks()
	id := uuid.Must(uuid.NewV7())
	unlock, err := l.lock(context.Background(), id)
	require.NoError(t, err)
	cctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err = l.lock(cctx, id)
	require.Error(t, err, "持锁期间第二个等待者应随 ctx 超时放弃")
	other, err := l.lock(context.Background(), uuid.Must(uuid.NewV7()))
	require.NoError(t, err, "不同运行时互不阻塞")
	other()
	unlock()
	unlock2, err := l.lock(context.Background(), id)
	require.NoError(t, err)
	unlock2()
	assert.Equal(t, 0, l.size(), "无人持有/等待时应回收条目")
}
