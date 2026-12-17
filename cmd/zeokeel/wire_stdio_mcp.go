package main

import (
	"context"
	"io"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/federation"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// stdioHost 把 platform 的连接进程管理适配为 federation.StdioHost（命令型自定义连接，第 23.5.8 节，ADR-414）。
type stdioHost struct{ p *platform.Service }

func (h stdioHost) Available() (bool, string) { return h.p.RuntimeAvailable() }

func (h stdioHost) Install(ctx context.Context, serverID, userID uuid.UUID, steps []federation.StdioStep) (federation.StdioInstallResult, error) {
	ps := make([]platform.StdioMCPStep, len(steps))
	for i, s := range steps {
		ps[i] = platform.StdioMCPStep{Label: s.Label, Argv: s.Argv, Env: s.Env}
	}
	r, err := h.p.StdioMCPInstall(ctx, serverID, userID, ps)
	return federation.StdioInstallResult{OK: r.OK, Log: r.Log, FailedStep: r.FailedStep, ExitCode: r.ExitCode, Missing: r.Missing,
		TimedOut: r.TimedOut}, err
}

func (h stdioHost) Open(ctx context.Context, l federation.StdioLaunch) (federation.StdioProcess, bool, error) {
	p, started, err := h.p.StdioMCPOpen(ctx, platform.StdioMCPLaunch{ServerID: l.ServerID, UserID: l.UserID, Title: l.Title,
		Command: l.Command, Env: l.Env, WorkDir: l.WorkDir, Key: l.Key})
	if err != nil {
		return nil, false, err
	}
	return stdioProc{p}, started, nil
}

func (h stdioHost) Stop(serverID uuid.UUID, why string) { h.p.StdioMCPStop(serverID, why) }

func (h stdioHost) Cleanup(ctx context.Context, serverID, userID uuid.UUID, dir string) error {
	return h.p.StdioMCPCleanup(ctx, serverID, userID, dir)
}

func (h stdioHost) State(serverID uuid.UUID) federation.StdioRunState {
	st := h.p.StdioMCPState(serverID)
	return federation.StdioRunState{Running: st.Running, StartedAt: st.StartedAt}
}

func (h stdioHost) Log(serverID uuid.UUID) (string, bool) { return h.p.StdioMCPLog(serverID) }

type stdioProc struct{ p *platform.StdioMCPProc }

func (s stdioProc) Stdin() io.WriteCloser { return s.p.Stdin() }
func (s stdioProc) Stdout() io.ReadCloser { return s.p.Stdout() }
func (s stdioProc) Done() <-chan struct{} { return s.p.Done() }
func (s stdioProc) StartedAt() time.Time  { return s.p.StartedAt() }
func (s stdioProc) Busy() func()          { return s.p.Busy() }
func (s stdioProc) Exit() federation.StdioExit {
	e := s.p.Exit()
	return federation.StdioExit{At: e.At, ExitCode: e.ExitCode, Stopped: e.Stopped, Reclaimed: e.Reclaimed, TimedOut: e.TimedOut,
		Missing: e.Missing, Err: e.Err}
}
