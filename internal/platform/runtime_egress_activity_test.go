package platform

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// ADR-241：ExecRuntime 在命令前后读取出网代理的任务访问计数，差值即本次命令的出网次数。
func TestRuntimeExecReportsEgressActivity(t *testing.T) {
	e, eng := newRuntimeTestEnv(t, nil)
	ctx := context.Background()
	user := e.seedUser(t, uniq("rt-egact"))
	task := e.seedRuntimeTask(t, user, "running")
	rt, err := e.svc.EnsureRuntime(ctx, EnsureRuntimeInput{UserID: user, SessionID: uuid.Must(uuid.NewV7())})
	require.NoError(t, err)

	cases := []struct {
		name   string
		visits int64
		want   int64
	}{
		{"本地计算不出网", 0, 0},
		{"curl 外部网站", 2, 2},
		{"再次本地命令（计数是差值，不累计历史）", 0, 0},
	}
	for _, c := range cases {
		eng.setExec(func(ctx context.Context, req sandbox.ExecRequest) (*sandbox.ExecResult, error) {
			eng.addEgressActivity(task.String(), c.visits)
			return &sandbox.ExecResult{ExitCode: 0}, nil
		})
		res, err := e.svc.ExecRuntime(ctx, RuntimeExecInput{UserID: user, RuntimeID: &rt.ID, TaskID: &task, Actor: &user, Command: []string{"true"}})
		require.NoError(t, err, c.name)
		require.Equal(t, c.want, res.EgressRequests, c.name)
	}
}
