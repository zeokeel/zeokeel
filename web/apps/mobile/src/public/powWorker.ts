// 工作量证明的 Web Worker（见 pow.ts）。
import { solvePoW } from './pow.ts'

self.onmessage = async (e: MessageEvent<{ challenge: string; bits: number }>) => {
  try {
    const nonce = await solvePoW(e.data.challenge, e.data.bits)
    self.postMessage({ nonce })
  } catch {
    self.postMessage({})
  }
}
