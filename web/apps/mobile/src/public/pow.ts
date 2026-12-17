// 浏览器端工作量证明（规格第 11.11 节，ADR-086）：找到 nonce 使 sha256(challenge ‖ nonce) 的前 bits 位为 0。
// 页面打开后即在 Web Worker 中计算（powWorker.ts），用户填写期间完成，提交时无感。

/** 摘要的前导零位数。 */
export function leadingZeroBits(sum: Uint8Array): number {
  let n = 0
  for (const b of sum) {
    if (b === 0) {
      n += 8
      continue
    }
    return n + Math.clz32(b) - 24
  }
  return n
}

const enc = new TextEncoder()

/** 逐个尝试 nonce（十进制字符串）；signal 中止时抛出 AbortError。 */
export async function solvePoW(challenge: string, bits: number, signal?: AbortSignal): Promise<string> {
  if (bits <= 0) return '0'
  for (let i = 0; ; i++) {
    if (i % 1024 === 0 && signal?.aborted) throw new DOMException('已中止', 'AbortError')
    const nonce = String(i)
    const sum = new Uint8Array(await crypto.subtle.digest('SHA-256', enc.encode(challenge + nonce)))
    if (leadingZeroBits(sum) >= bits) return nonce
  }
}

/**
 * startPoW 在 Web Worker 中计算（CSP worker-src 'self' 允许）；浏览器不支持 Worker 时在主线程计算。
 * 返回结果与取消函数。
 */
export function startPoW(challenge: string, bits: number): { result: Promise<string>; cancel: () => void } {
  if (bits <= 0) return { result: Promise.resolve('0'), cancel: () => {} }
  if (typeof Worker === 'undefined') {
    const ac = new AbortController()
    return { result: solvePoW(challenge, bits, ac.signal), cancel: () => ac.abort() }
  }
  const w = new Worker(new URL('./powWorker.ts', import.meta.url), { type: 'module' })
  const result = new Promise<string>((resolve, reject) => {
    w.onmessage = (e: MessageEvent<{ nonce?: string }>) => {
      if (typeof e.data?.nonce === 'string') resolve(e.data.nonce)
      else reject(new Error('工作量证明计算失败'))
      w.terminate()
    }
    w.onerror = () => {
      w.terminate()
      // Worker 加载失败（例如被拦截）时退回主线程
      solvePoW(challenge, bits).then(resolve, reject)
    }
  })
  w.postMessage({ challenge, bits })
  return { result, cancel: () => w.terminate() }
}
