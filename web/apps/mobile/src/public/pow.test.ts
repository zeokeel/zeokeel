import { describe, expect, it } from 'vitest'
import { leadingZeroBits, solvePoW } from './pow.ts'

const sha = async (s: string) => new Uint8Array(await crypto.subtle.digest('SHA-256', new TextEncoder().encode(s)))

describe('工作量证明（ADR-086）', () => {
  it('leadingZeroBits 按位计算前导零', () => {
    expect(leadingZeroBits(new Uint8Array([0, 0x0f, 0xff]))).toBe(12)
    expect(leadingZeroBits(new Uint8Array([0x80]))).toBe(0)
    expect(leadingZeroBits(new Uint8Array([0, 0]))).toBe(16)
  })

  it('solvePoW 找到满足难度的 nonce', async () => {
    const nonce = await solvePoW('abc', 8)
    expect(nonce.length).toBeLessThanOrEqual(64)
    expect(leadingZeroBits(await sha(`abc${nonce}`))).toBeGreaterThanOrEqual(8)
  })

  it('难度为 0 时直接返回', async () => {
    expect(await solvePoW('abc', 0)).toBe('0')
  })

  it('可中止', async () => {
    const ac = new AbortController()
    ac.abort()
    await expect(solvePoW('abc', 30, ac.signal)).rejects.toThrow()
  })
})
