package browser

import (
	"encoding/json"
	"strings"
	"time"
)

// 员工叫停（第 21.10.5 节，ADR-475）：员工点页内横幅的「停止」、弹窗的「停止助理」、关闭助理标签组，
// 或把助理的标签页拖出标签组（tab_taken_over）时，插件先在本地中止进行中的动作（以 user_stopped 失败），
// 再发 {"type":"user_stop","reason","tabId?"}。
// 平台把该连接上正在使用浏览器的任务（在途请求所属任务与最近一次使用浏览器的任务）记为已叫停：
// 这些任务之后的浏览器动作（打开、脚本、页面动作）一律返回 user_stopped、不再下发到插件；
// 其他任务（例如员工随后发起的新对话）不受影响。叫停记录随连接会话结束而清空。

// CodeUserStopped 表示员工在浏览器中叫停了助理的操作。
const CodeUserStopped = "user_stopped"

// FeatureUserStop 是 auth_ok.features 中表示平台接受 user_stop 帧的特性名（旧平台不认识该帧，插件据此决定是否发送）。
const FeatureUserStop = "user_stop"

// bridgeFeatures 是本平台在 auth_ok 中声明的特性。
var bridgeFeatures = []string{FeatureUserStop}

const maxStoppedTasks = 200

type userStopInbound struct {
	Reason string `json:"reason"`
	TabID  int    `json:"tabId"`
}

// userStopReasons 是允许的叫停来源（其他值按 banner 记录）。
// bounded: 只读常量表，初始化后不再写入。
var userStopReasons = map[string]bool{"banner": true, "popup": true, "group_closed": true, "tab_taken_over": true}

// noteTaskLocked 记录最近一次使用浏览器的任务（调用方持有 b.mu）。
func (s *session) noteTaskLocked(taskID string) {
	if taskID != "" {
		s.lastTaskID = taskID
	}
}

// stoppedErrLocked 返回任务已被员工叫停的错误（调用方持有 b.mu）。
func (s *session) stoppedErrLocked(taskID string) *Error {
	if taskID == "" || s.stopped == nil {
		return nil
	}
	if _, ok := s.stopped[taskID]; !ok {
		return nil
	}
	return &Error{Code: CodeUserStopped, Message: "员工已在浏览器中叫停了助理的操作"}
}

func (b *Bridge) handleUserStop(c *connState, raw []byte) bool {
	var msg userStopInbound
	if err := json.Unmarshal(raw, &msg); err != nil {
		return b.protocolViolation(c, "user_stop 消息格式非法")
	}
	reason := strings.TrimSpace(msg.Reason)
	if !userStopReasons[reason] {
		reason = "banner"
	}
	now := time.Now()
	b.mu.Lock()
	s := b.currentSessionLocked(c)
	if s == nil {
		b.mu.Unlock()
		return true
	}
	tasks := map[string]bool{}
	if s.lastTaskID != "" {
		tasks[s.lastTaskID] = true
	}
	for _, req := range s.requests {
		if req.taskID != "" {
			tasks[req.taskID] = true
		}
	}
	if s.stopped == nil {
		s.stopped = make(map[string]time.Time)
	}
	for id := range tasks {
		if len(s.stopped) >= maxStoppedTasks {
			break
		}
		s.stopped[id] = now
	}
	userID, sessionID := s.userID, s.id
	b.mu.Unlock()
	b.logger.Info("员工在浏览器中叫停助理", "session", sessionID, "reason", reason, "tasks", len(tasks))
	result := mustMarshalJSON(map[string]any{"reason": reason})
	if len(tasks) == 0 {
		b.addActivity(ActivityEntry{At: now, UserID: userID, SessionID: sessionID, Action: "user_stop", Outcome: OutcomeOK, TabID: msg.TabID, Result: result})
	}
	for id := range tasks {
		b.addActivity(ActivityEntry{At: now, UserID: userID, SessionID: sessionID, TaskID: id, Action: "user_stop", Outcome: OutcomeOK, TabID: msg.TabID, Result: result})
	}
	return true
}
