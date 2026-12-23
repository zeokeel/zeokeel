import { describe, expect, it, vi } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { RuntimeConcurrencyView } from './RuntimeConcurrencyCard.tsx'
import { concurrencyError, setRuntimeConcurrency } from './runtimeConcurrency.ts'

const auto = { value: null, auto: 102, effective: 102, memoryMB: 131072 }

describe('运行环境 → 同时执行数（ADR-524）', () => {
  it('设置与恢复自动：手动值原样提交，恢复自动提交 null', async () => {
    const call = vi.fn().mockResolvedValue(auto)
    await setRuntimeConcurrency({ call }, 64, { idempotencyKey: 'k' })
    expect(call).toHaveBeenCalledWith('platform.runtime.concurrency.set', { value: 64 }, { idempotencyKey: 'k' })
    await setRuntimeConcurrency({ call }, null)
    expect(call).toHaveBeenLastCalledWith('platform.runtime.concurrency.set', { value: null }, {})
  })

  it('范围校验：1–100000 的整数', () => {
    expect(concurrencyError(1)).toBe(false)
    expect(concurrencyError(100000)).toBe(false)
    for (const bad of [0, -1, 100001, 1.5]) expect(concurrencyError(bad)).toBe(true)
  })

  it('自动模式：显示按内存计算的值与公式，说明这是同时执行的员工数而不是员工人数上限', async () => {
    const html = await renderHtml(
      <RuntimeConcurrencyView
        data={auto}
        mode="auto"
        value={null}
        busy={false}
        onMode={() => {}}
        onValue={() => {}}
        onSave={() => {}}
      />,
    )
    expect(html).toContain('data-zk="runtime-concurrency"')
    expect(html).toContain('102')
    expect(html).toContain('128 GB')
    expect(html).toContain('不限制员工人数')
    expect(html).toContain('排队')
    expect(html).toContain('data-action="runtime-concurrency-save"')
  })

  it('手动模式：输入框可编辑，超出范围时提示', async () => {
    const html = await renderHtml(
      <RuntimeConcurrencyView
        data={{ ...auto, value: 40, effective: 40 }}
        mode="manual"
        value={0}
        busy={false}
        onMode={() => {}}
        onValue={() => {}}
        onSave={() => {}}
      />,
    )
    expect(html).toContain('aria-label="同时执行数"')
    expect(html).toContain('1–100000')
  })
})
