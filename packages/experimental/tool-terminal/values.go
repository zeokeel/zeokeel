// Go-only: the canonical tool values of DSH packages/experimental/tool-terminal/src/index.ts.
//
// DSH returns the registry's objects as they are; the Go registry types
// omit absent exit codes and signals, while the tool output schemas require
// `exitCode` and `signal` (as `null`) on an exited status. These carriers
// keep the DSH JSON shapes.

package toolterminal

import (
	"encoding/json"

	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
)

// SessionStatus is a TerminalSessionStatus whose exited form always carries
// `exitCode` and `signal` (null when absent).
type SessionStatus struct {
	terminal.TerminalSessionStatus
}

// MarshalJSON implements json.Marshaler.
func (s SessionStatus) MarshalJSON() ([]byte, error) {
	if s.Kind == "running" {
		return json.Marshal(struct {
			Kind string `json:"kind"`
		}{s.Kind})
	}
	return json.Marshal(struct {
		Kind     string  `json:"kind"`
		ExitCode *int    `json:"exitCode"`
		Signal   *string `json:"signal"`
	}{s.Kind, s.ExitCode, s.Signal})
}

// UnmarshalJSON implements json.Unmarshaler.
func (s *SessionStatus) UnmarshalJSON(data []byte) error {
	return json.Unmarshal(data, &s.TerminalSessionStatus)
}

// SessionSnapshot is an owner-visible summary of one published PTY session.
type SessionSnapshot struct {
	SessionID string        `json:"sessionId"`
	Name      *string       `json:"name,omitempty"`
	Type      string        `json:"type"`
	Pid       *int          `json:"pid,omitempty"`
	Status    SessionStatus `json:"status"`
}

func snapshotOf(snapshot terminal.TerminalSessionSnapshot) SessionSnapshot {
	return SessionSnapshot{SessionID: snapshot.SessionID, Name: snapshot.Name, Type: snapshot.Type, Pid: snapshot.Pid,
		Status: SessionStatus{snapshot.Status}}
}

// SpawnValue is the `terminal_open` value: the published session and its MOTD.
type SpawnValue struct {
	SessionSnapshot
	Motd string `json:"motd"`
}

// SendValue is the `terminal_send` value: `background` with JobID, or
// `foreground` with the settled send.
type SendValue struct {
	Kind          string
	JobID         string
	Viewport      string
	WaitReason    terminal.TerminalWaitReason
	SessionStatus SessionStatus
	Truncated     bool
}

// sendMeta is the foreground presentation metadata.
type sendMeta struct {
	Viewport      string                      `json:"viewport"`
	WaitReason    terminal.TerminalWaitReason `json:"waitReason"`
	SessionStatus SessionStatus               `json:"sessionStatus"`
	Truncated     bool                        `json:"truncated"`
}

type foregroundJSON struct {
	Kind string `json:"kind"`
	sendMeta
}

type backgroundJSON struct {
	Kind  string `json:"kind"`
	JobID string `json:"jobId"`
}

// MarshalJSON implements json.Marshaler.
func (v SendValue) MarshalJSON() ([]byte, error) {
	if v.Kind == "background" {
		return json.Marshal(backgroundJSON{Kind: v.Kind, JobID: v.JobID})
	}
	return json.Marshal(foregroundJSON{Kind: v.Kind, sendMeta: v.meta()})
}

// UnmarshalJSON implements json.Unmarshaler.
func (v *SendValue) UnmarshalJSON(data []byte) error {
	var decoded struct {
		Kind          string                      `json:"kind"`
		JobID         string                      `json:"jobId"`
		Viewport      string                      `json:"viewport"`
		WaitReason    terminal.TerminalWaitReason `json:"waitReason"`
		SessionStatus SessionStatus               `json:"sessionStatus"`
		Truncated     bool                        `json:"truncated"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*v = SendValue(decoded)
	return nil
}

func (v SendValue) meta() sendMeta {
	return sendMeta{Viewport: v.Viewport, WaitReason: v.WaitReason, SessionStatus: v.SessionStatus, Truncated: v.Truncated}
}

func (v SendValue) result() terminal.TerminalSendResult {
	return terminal.TerminalSendResult{Viewport: v.Viewport, WaitReason: v.WaitReason, SessionStatus: v.SessionStatus.TerminalSessionStatus, Truncated: v.Truncated}
}

// CloseValue is the `terminal_close` value.
type CloseValue struct {
	SessionID string `json:"sessionId"`
	// Outcome is 'closed' | 'already-closing'.
	Outcome string `json:"outcome"`
}
