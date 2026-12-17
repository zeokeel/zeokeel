package run

import (
	"context"
	"fmt"
	"runtime/debug"
	"sync"
)

// PanicError 包装 goroutine 中的 panic。
type PanicError struct {
	Name  string
	Value any
	Stack []byte
}

func (e *PanicError) Error() string { return fmt.Sprintf("goroutine %s panic: %v", e.Name, e.Value) }

// Group 运行一组 goroutine：任一返回错误即取消其余，Wait 返回第一个错误。
type Group struct {
	cancel context.CancelFunc
	wg     sync.WaitGroup
	once   sync.Once
	err    error
	ctx    context.Context
}

// WithContext 创建 Group 与派生的上下文。
func WithContext(parent context.Context) (*Group, context.Context) {
	ctx, cancel := context.WithCancel(parent)
	return &Group{cancel: cancel, ctx: ctx}, ctx
}

// Go 启动一个命名的 goroutine。
func (g *Group) Go(name string, fn func(ctx context.Context) error) {
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		if err := safe(name, g.ctx, fn); err != nil {
			g.once.Do(func() {
				g.err = err
				g.cancel()
			})
		}
	}()
}

// Wait 等待全部 goroutine 结束并返回第一个错误。
func (g *Group) Wait() error {
	g.wg.Wait()
	g.cancel()
	return g.err
}

// Go 启动一个独立的后台 goroutine；错误（含 panic）交给 onErr。
func Go(ctx context.Context, name string, fn func(ctx context.Context) error, onErr func(name string, err error)) {
	go func() {
		if err := safe(name, ctx, fn); err != nil && onErr != nil {
			onErr(name, err)
		}
	}()
}

func safe(name string, ctx context.Context, fn func(ctx context.Context) error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = &PanicError{Name: name, Value: r, Stack: debug.Stack()}
		}
	}()
	return fn(ctx)
}
