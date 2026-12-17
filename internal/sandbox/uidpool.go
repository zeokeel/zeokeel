package sandbox

import (
	"errors"
	"fmt"
	"sort"
	"sync"
)

// uid 池错误。
var (
	// ErrUIDExhausted 表示区间内没有空闲 uid。
	ErrUIDExhausted = errors.New("uid 池已耗尽")
	// ErrUIDInvalid 表示 uid/gid 不在允许区间内。
	ErrUIDInvalid = errors.New("uid 不在允许区间")
	// ErrUIDConflict 表示 uid 已被占用。
	ErrUIDConflict = errors.New("uid 已被占用")
	// ErrUIDNotAllocated 表示释放的 uid 当前未被占用。
	ErrUIDNotAllocated = errors.New("uid 未被占用")
)

// UIDPool 是进程内 uid 池（纯逻辑，线程安全）。
//
// 生产环境里 uid 归员工所有：platform.runtime_uid（host_uid 全表唯一）为每位员工固定一个 uid，同一员工的
// 多个运行时共用（20.2.4，ADR-315）。本池只供调用方在内存中分配/预留/校验（测试使用），不承担数据库持久化。
type UIDPool struct {
	mu     sync.Mutex
	bounds UIDBounds
	used   map[uint32]UIDPair
}

// NewUIDPool 创建区间为 bounds 的 uid 池。
func NewUIDPool(bounds UIDBounds) (*UIDPool, error) {
	if bounds.Min == 0 || bounds.Min > bounds.Max || bounds.Max > 4294967294 {
		return nil, fmt.Errorf("%w：uid 区间 %d-%d 非法", ErrUIDInvalid, bounds.Min, bounds.Max)
	}
	return &UIDPool{bounds: bounds, used: make(map[uint32]UIDPair)}, nil
}

// Bounds 返回池的区间。
func (p *UIDPool) Bounds() UIDBounds { return p.bounds }

// Allocate 从区间最小值开始扫描，分配第一个空闲 uid（gid 与 uid 相同），返回映射对。
func (p *UIDPool) Allocate() (UIDPair, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id := p.bounds.Min; id <= p.bounds.Max; id++ {
		if _, ok := p.used[id]; !ok {
			pair := UIDPair{UID: id, GID: id}
			p.used[id] = pair
			return pair, nil
		}
	}
	return UIDPair{}, fmt.Errorf("%w：区间 %d-%d 内无空闲 uid", ErrUIDExhausted, p.bounds.Min, p.bounds.Max)
}

// Reserve 预留调用方已分配（例如数据库活跃行中已占用）的 uid/gid；越界或冲突返回错误。
func (p *UIDPool) Reserve(pair UIDPair) error {
	if err := ValidateUIDPair(p.bounds, pair); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.used[pair.UID]; ok {
		return fmt.Errorf("%w：uid %d", ErrUIDConflict, pair.UID)
	}
	p.used[pair.UID] = pair
	return nil
}

// Release 释放已占用的 uid（会话销毁后回池）；未占用返回 ErrUIDNotAllocated。
func (p *UIDPool) Release(uid uint32) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.used[uid]; !ok {
		return fmt.Errorf("%w：uid %d", ErrUIDNotAllocated, uid)
	}
	delete(p.used, uid)
	return nil
}

// InUse 判断 uid 是否已被占用。
func (p *UIDPool) InUse(uid uint32) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.used[uid]
	return ok
}

// Used 按 uid 升序返回当前已占用的映射对快照。
func (p *UIDPool) Used() []UIDPair {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]UIDPair, 0, len(p.used))
	for _, pair := range p.used {
		out = append(out, pair)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UID < out[j].UID })
	return out
}
