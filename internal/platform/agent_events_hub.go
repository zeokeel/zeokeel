package platform

import (
	"sync"
	"time"

	"github.com/google/uuid"
)

// Agent 任务事件流的进程内唤醒中心（第 20.6.4 节，ADR-201）。
//
// 事件写入时在同一事务内发出 zeokeel_events/agent_task_event（key = 任务 ID）；cmd/zeokeel 的共享 listen 连接收到后
// 调用 WakeAgentTaskEvents 唤醒订阅该任务的 SSE 连接，订阅者再按 since 读库。通知只是唤醒信号：丢失（listen 断线、
// 进程间竞态）由兜底轮询补齐，序号与补齐语义不变。
//
// 未接通知（EnableAgentEventNotify 未调用，如单元/集成测试或未启动 listener 的进程）时退回原 200ms 轮询。
const (
	agentEventsPollFallbackDefault = 5 * time.Second
)

type agentEventHub struct {
	mu       sync.Mutex
	subs     map[uuid.UUID]map[chan struct{}]struct{}
	notify   bool
	fallback time.Duration
}

// bounded: 按 *Service 实例一项（进程内只有一个 Service）。
var agentEventHubs sync.Map // *Service -> *agentEventHub

func (s *Service) agentEventHub() *agentEventHub {
	if v, ok := agentEventHubs.Load(s); ok {
		return v.(*agentEventHub)
	}
	h := &agentEventHub{subs: map[uuid.UUID]map[chan struct{}]struct{}{}}
	actual, _ := agentEventHubs.LoadOrStore(s, h)
	return actual.(*agentEventHub)
}

// EnableAgentEventNotify 声明本进程已接通 zeokeel_events 的 agent_task_event 唤醒（cmd/zeokeel startListener 调用）；
// 之后订阅者以 fallback（<=0 时 5 秒）为兜底轮询间隔。
func (s *Service) EnableAgentEventNotify(fallback time.Duration) {
	if fallback <= 0 {
		fallback = agentEventsPollFallbackDefault
	}
	h := s.agentEventHub()
	h.mu.Lock()
	h.notify, h.fallback = true, fallback
	h.mu.Unlock()
}

// WakeAgentTaskEvents 唤醒订阅该任务事件的本地订阅者（taskID 非法时忽略）。
func (s *Service) WakeAgentTaskEvents(taskID string) {
	id, err := uuid.Parse(taskID)
	if err != nil {
		return
	}
	h := s.agentEventHub()
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs[id] {
		wakeChan(ch)
	}
}

// WakeAllAgentTaskEvents 唤醒全部订阅者（listen 连接重连后调用：期间可能丢失通知）。
func (s *Service) WakeAllAgentTaskEvents() {
	h := s.agentEventHub()
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, set := range h.subs {
		for ch := range set {
			wakeChan(ch)
		}
	}
}

func wakeChan(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default: // 已有待处理的唤醒，合并
	}
}

// subscribe 登记一个订阅者，返回唤醒通道、兜底轮询间隔与注销函数。
func (h *agentEventHub) subscribe(taskID uuid.UUID) (<-chan struct{}, time.Duration, func()) {
	ch := make(chan struct{}, 1)
	h.mu.Lock()
	set := h.subs[taskID]
	if set == nil {
		set = map[chan struct{}]struct{}{}
		h.subs[taskID] = set
	}
	set[ch] = struct{}{}
	interval := agentEventsPollInterval
	if h.notify {
		interval = h.fallback
	}
	h.mu.Unlock()
	return ch, interval, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if set := h.subs[taskID]; set != nil {
			delete(set, ch)
			if len(set) == 0 {
				delete(h.subs, taskID)
			}
		}
	}
}
