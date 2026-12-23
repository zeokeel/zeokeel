package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 同时执行数（ADR-524，第 20.3.6 节）：每个 worker 实例同时执行多少个 Agent 任务（个人助理对话、定时任务、子任务，
// 都可能用到助理电脑）。它限制的是「同一时刻有多少个员工的任务在执行」，不限制员工人数；超出的任务排队，按优先级依次执行。
//   - 管理员设置存 platform.setting 的 runtime.concurrency（JSON 整数）；没有这项设置（新装、从老版本升级）时自动计算：
//     本机可用内存（GB）× 80% 取整，至少 1（每个执行约按 1 GB 估算，默认内存上限即 1 GB）；
//   - worker 每轮读取当前值，修改后不用重启；调小时不打断正在执行的任务，只是不再领取新任务。

// SettingRuntimeConcurrency 是同时执行数的设置键（只能经 platform.runtime.concurrency.set 修改）。
const SettingRuntimeConcurrency = "runtime.concurrency"

const (
	runtimeConcurrencyMin = 1
	runtimeConcurrencyMax = 100000
)

// autoRuntimeConcurrency 按本机内存计算默认同时执行数：内存（GB）× 80% 向下取整，至少 1。
func autoRuntimeConcurrency(capa RuntimeCapacity) int {
	return max(1, capa.MemoryMB*8/10/1024)
}

// loadRuntimeConcurrencyTx 读取管理员设置的同时执行数；没有设置时 ok 为 false。
func loadRuntimeConcurrencyTx(ctx context.Context, tx pgx.Tx) (n int, ok bool, err error) {
	raw, err := store.GetSetting(ctx, tx, SettingRuntimeConcurrency)
	if errors.Is(err, store.ErrNotFound) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("读取同时执行数: %w", err)
	}
	if err := json.Unmarshal(raw, &n); err != nil || n < runtimeConcurrencyMin {
		return 0, false, nil // 值损坏时按自动处理
	}
	return n, true, nil
}

// AgentWorkerConcurrency 返回当前同时执行数（worker 每轮调用）：管理员设置，否则按本机内存自动计算。读取失败时返回 0（worker 沿用上一次的值）。
func (s *Service) AgentWorkerConcurrency(ctx context.Context) int {
	var n int
	var ok bool
	if err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		n, ok, err = loadRuntimeConcurrencyTx(ctx, tx)
		return err
	}); err != nil {
		return 0
	}
	if ok {
		return n
	}
	return autoRuntimeConcurrency(s.capacity(ctx))
}

func (s *Service) runtimeConcurrencyOut(ctx context.Context, n int, manual bool) map[string]any {
	capa := s.capacity(ctx)
	auto := autoRuntimeConcurrency(capa)
	out := map[string]any{"value": nil, "auto": auto, "effective": auto, "memoryMB": capa.MemoryMB}
	if manual {
		out["value"], out["effective"] = n, n
	}
	return out
}

// runtimeConcurrencySpecs 返回同时执行数的查看与设置能力（仅界面，platform_admin）。
func (s *Service) runtimeConcurrencySpecs() []contract.CapabilitySpec {
	props := `"value":{"type":["integer","null"]},"auto":{"type":"integer"},"effective":{"type":"integer"},"memoryMB":{"type":"integer"}`
	out := outSchema(props, "value", "auto", "effective", "memoryMB")
	get := querySpec("platform.runtime.concurrency.get", "查看同时执行数",
		"读取每个实例同时执行的 Agent 任务数（effective）：管理员设置的值（value，未设置为 null）或按本机内存自动计算的值（auto = 内存 GB × 80% 取整）。"+
			"它限制同一时刻有多少个员工的任务在执行（会用到助理电脑），不限制员工人数；超出的任务排队。仅平台管理员（第 20.3.6 节，ADR-524）。",
		``, out, s.runtimeConcurrencyGet,
		ex("查看同时执行数", `{}`, `{"value":null,"auto":102,"effective":102,"memoryMB":131072}`))
	set := mutationSpec("platform.runtime.concurrency.set", "设置同时执行数",
		fmt.Sprintf("设置每个实例同时执行的 Agent 任务数（%d–%d），null 恢复按本机内存自动计算。下一轮调度生效，不用重启；调小时正在执行的任务不受影响。仅平台管理员；写审计。",
			runtimeConcurrencyMin, runtimeConcurrencyMax),
		contract.RiskMedium, false, `"value":{"type":["integer","null"]}`, out, []string{"value"}, s.runtimeConcurrencySet,
		ex("设置为 64", `{"value":64}`, ""), ex("恢复自动", `{"value":null}`, ""))
	specs := []contract.CapabilitySpec{get, set}
	for i := range specs {
		uiOnly(&specs[i])
	}
	return specs
}

func (s *Service) runtimeConcurrencyGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if err := s.runtimeAdminOnly(ctx, c, "仅平台管理员可查看同时执行数"); err != nil {
		return nil, err
	}
	var n int
	var ok bool
	if err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		n, ok, err = loadRuntimeConcurrencyTx(ctx, tx)
		return err
	}); err != nil {
		return nil, err
	}
	return result(s.runtimeConcurrencyOut(ctx, n, ok)), nil
}

func (s *Service) runtimeConcurrencySet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if err := s.runtimeAdminOnly(ctx, c, "仅平台管理员可设置同时执行数"); err != nil {
		return nil, err
	}
	var in struct {
		Value json.RawMessage `json:"value"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	var n int
	manual := len(in.Value) > 0 && !bytes.Equal(bytes.TrimSpace(in.Value), []byte("null"))
	if manual {
		if err := json.Unmarshal(in.Value, &n); err != nil || n < runtimeConcurrencyMin || n > runtimeConcurrencyMax {
			return nil, validation("value", reasonInvalid, fmt.Sprintf("同时执行数必须是 %d–%d 的整数", runtimeConcurrencyMin, runtimeConcurrencyMax))
		}
	}
	actor := c.Principal.UserID
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		old, oldOK, err := loadRuntimeConcurrencyTx(ctx, tx)
		if err != nil {
			return nil, err
		}
		if manual {
			err = store.PutSetting(ctx, tx, SettingRuntimeConcurrency, n, actor.String(), s.d.Now())
		} else {
			_, err = tx.Exec(ctx, `DELETE FROM platform.setting WHERE key = $1`, SettingRuntimeConcurrency)
		}
		if err != nil {
			return nil, err
		}
		oldV, newV := any(nil), any(nil)
		if oldOK {
			oldV = old
		}
		if manual {
			newV = n
		}
		return &outcome{Value: s.runtimeConcurrencyOut(ctx, n, manual), Summary: map[string]any{"old": oldV, "new": newV}}, nil
	})
}
