package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// Agent 任务事件增量读取（SSE，第 20.6.4 节）。对话流式与任务进度共用一条 SSE 通道：
//   - 非流式调用（或 follow=false）：返回当前快照 {taskId, state, lastSeq, events}，用于轮询/测试；
//   - 流式调用（Accept: text/event-stream 且 follow=true）：先从 since 补齐历史事件，再持续输出
//     `event: task_event` 直到任务进入终态；每条事件 data 为 {taskId, seq, at, type, payload}；
//     结束时以 result 事件返回 {taskId, state, lastSeq}；心跳（15s）由 HTTP 适配器负责。
//
// 权限：仅登录用户可调用，且只能读取本人任务（platform_admin 可读全部）；不存在/非本人统一 not_found。
// 唤醒：事件写入同事务发出 zeokeel_events/agent_task_event，共享 listen 连接按任务 ID 唤醒订阅者（agent_events_hub.go，ADR-201）；
// 已接通知时兜底轮询 5 秒，未接通知（测试/未启动 listener）时按 agentEventsPollInterval 轮询。
const (
	agentEventsPollInterval = 200 * time.Millisecond
	agentEventsPageSize     = 200
	agentEventsSnapshotMax  = 1000
)

type agentEventOut struct {
	TaskID  uuid.UUID       `json:"taskId"`
	Seq     int64           `json:"seq"`
	At      time.Time       `json:"at"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

type agentEventsSnapshotOut struct {
	TaskID  uuid.UUID       `json:"taskId"`
	State   TaskState       `json:"state"`
	LastSeq int64           `json:"lastSeq"`
	Events  []agentEventOut `json:"events,omitempty"`
}

type agentEventsStreamOut struct {
	TaskID  uuid.UUID `json:"taskId"`
	State   TaskState `json:"state"`
	LastSeq int64     `json:"lastSeq"`
}

func agentEventOf(ev TaskEvent) agentEventOut {
	payload := ev.Payload
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	return agentEventOut{TaskID: ev.TaskID, Seq: ev.Seq, At: ev.At, Type: ev.Type, Payload: payload}
}

func (s *Service) agentEventsSpecs() []contract.CapabilitySpec {
	eventOut := outSchema(
		`"taskId":`+uuidType+`,"seq":{"type":"integer"},"at":`+dateTime+`,"type":{"type":"string"},"payload":{"type":"object"}`,
		"taskId", "seq", "at", "type", "payload")
	out := outSchema(
		`"taskId":`+uuidType+`,"state":`+agentTaskStateEnum+`,"lastSeq":{"type":"integer"},`+
			`"events":{"type":"array","items":`+eventOut+`}`,
		"taskId", "state", "lastSeq")
	in := prop("taskId", uuidType) + "," +
		prop("since", `{"type":"integer","minimum":0,"description":"只返回 seq 大于该值的事件（断线补齐）"}`) + "," +
		prop("follow", `{"type":"boolean","description":"流式调用时是否持续跟随到任务终态；默认 true；false 返回当前快照"}`)
	spec := querySpec("platform.agent.task.events", "读取 Agent 任务事件（SSE）",
		"按 seq 增量读取任务事件：非流式调用返回当前快照 {taskId, state, lastSeq, events}；"+
			"请求头 Accept: text/event-stream 且 follow=true（默认）时以 SSE 输出 `event: task_event`，data 为 {taskId, seq, at, type, payload}，"+
			"先补齐 since 之后的历史事件，再持续跟随直到任务进入终态（done/failed/cancelled），最后以 result 返回 {taskId, state, lastSeq}；"+
			"心跳由 HTTP 适配器每 15 秒发送。仅本人任务可读（platform_admin 不限）；不存在或非本人返回 not_found。",
		in, out, s.agentTaskEvents,
		ex("读取已完成任务的事件快照", `{"taskId":"`+agentTaskExampleDone+`"}`,
			`{"taskId":"`+agentTaskExampleDone+`","state":"done","lastSeq":0,"events":[]}`))
	spec.Expose = contract.Exposure{UI: true, MCP: false} // 仅界面：前端任务进度/对话流式；不暴露给 MCP/API/Agent
	spec.Tier = contract.TierExtended
	return []contract.CapabilitySpec{spec}
}

func (s *Service) agentTaskEvents(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		TaskID uuid.UUID `json:"taskId"`
		Since  int64     `json:"since"`
		Follow *bool     `json:"follow"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.TaskID == uuid.Nil {
		return nil, validationf("taskId", reasonRequired, "taskId 必填")
	}
	if in.Since < 0 {
		return nil, validationf("since", reasonInvalid, "since 不能为负")
	}
	me := c.Principal.UserID
	admin, err := s.isPlatformAdmin(ctx, me)
	if err != nil {
		return nil, err
	}
	task, err := s.GetTask(ctx, in.TaskID)
	if err != nil {
		return nil, err
	}
	if !admin && task.UserID != me {
		return nil, notFound("任务")
	}
	follow := in.Follow == nil || *in.Follow
	sink := contract.StreamSinkFrom(ctx)
	if sink == nil || !follow {
		// 非流式：快照（最多 agentEventsSnapshotMax 条；更多时按 lastSeq 继续拉取）。
		events, err := s.ListTaskEvents(ctx, in.TaskID, in.Since, agentEventsSnapshotMax)
		if err != nil {
			return nil, err
		}
		out := agentEventsSnapshotOut{TaskID: task.ID, State: task.State, LastSeq: in.Since, Events: make([]agentEventOut, 0, len(events))}
		for _, ev := range events {
			out.Events = append(out.Events, agentEventOf(ev))
			out.LastSeq = ev.Seq
		}
		return result(out), nil
	}

	// 立即建立流（响应头+心跳）：已追平且暂无新事件（waiting_approval/长模型调用等）时也每 15s 有心跳，不被代理断开（审计 M1）。
	if starter, ok := sink.(contract.StreamStarter); ok {
		if err := starter.Start(ctx); err != nil {
			return nil, fmt.Errorf("启动任务事件流: %w", err)
		}
	}
	since := in.Since
	// 断线续传（ADR-326）：请求未给 since（或为 0）时，以 SSE 请求头 Last-Event-ID（= 最后收到的 seq）续传
	if since == 0 {
		if v, perr := strconv.ParseInt(contract.LastEventIDFrom(ctx), 10, 64); perr == nil && v > 0 {
			since = v
		}
	}
	emit := func(events []TaskEvent) error {
		for _, ev := range events {
			data, err := json.Marshal(agentEventOf(ev))
			if err != nil {
				return fmt.Errorf("编码任务事件: %w", err)
			}
			if idSink, ok := sink.(contract.StreamIDSink); ok {
				err = idSink.EmitWithID(ctx, strconv.FormatInt(ev.Seq, 10), "task_event", data)
			} else {
				err = sink.Emit(ctx, "task_event", data)
			}
			if err != nil {
				return fmt.Errorf("写出任务事件: %w", err)
			}
			since = ev.Seq
		}
		return nil
	}
	// 本人在对话页看着这个任务：登记在场，任务结束时不再写 "任务已完成" 通知（agent_presence.go，ADR-427）
	refreshPresence := func() {}
	if task.UserID == me && task.ConversationID != uuid.Nil && !task.State.IsTerminal() {
		streamID, last := uuid.New(), time.Now()
		if err := s.touchConversationPresence(ctx, streamID, me, task.ConversationID); err != nil {
			s.d.Logger.Warn("登记对话在场失败", "task", task.ID, "err", err)
		}
		defer s.clearConversationPresence(context.WithoutCancel(ctx), streamID)
		refreshPresence = func() {
			if time.Since(last) < presenceRefresh {
				return
			}
			last = time.Now()
			if err := s.touchConversationPresence(ctx, streamID, me, task.ConversationID); err != nil && ctx.Err() == nil {
				s.d.Logger.Warn("续期对话在场失败", "task", task.ID, "err", err)
			}
		}
	}
	// 订阅先于首次读库：首次读与登记之间写入的事件也会触发唤醒，不会漏到下一次兜底轮询（ADR-201）。
	wake, interval, unsubscribe := s.agentEventHub().subscribe(in.TaskID)
	defer unsubscribe()
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		case <-wake:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
		refreshPresence()
		events, err := s.ListTaskEvents(ctx, in.TaskID, since, agentEventsPageSize)
		if err != nil {
			return nil, err
		}
		if err := emit(events); err != nil {
			return nil, err
		}
		if len(events) == agentEventsPageSize {
			// 本页可能未取完，立即继续；同时由下一次循环检查终态。
			timer.Reset(0)
			continue
		}
		cur, err := s.GetTask(ctx, in.TaskID)
		if err != nil {
			return nil, err
		}
		if cur.State.IsTerminal() {
			// 终态与最后一批事件可能分两次读：终态可见后再补一次，避免漏掉 state_change。
			tail, err := s.ListTaskEvents(ctx, in.TaskID, since, agentEventsPageSize)
			if err != nil {
				return nil, err
			}
			if len(tail) > 0 {
				if err := emit(tail); err != nil {
					return nil, err
				}
				continue
			}
			return result(agentEventsStreamOut{TaskID: cur.ID, State: cur.State, LastSeq: since}), nil
		}
		timer.Reset(interval)
	}
}
