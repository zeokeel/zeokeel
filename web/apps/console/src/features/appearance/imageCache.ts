import { useQuery } from '@tanstack/react-query'
import type { UiBackgroundImage } from '@zeokeel/api-client'
import { brandIds } from '@zeokeel/brand'
import { useApiClient } from '@zeokeel/renderer'
import type { BackdropImage } from '@zeokeel/ui'

export const IMAGE_CACHE_KEY = brandIds.storageKey('appearance.image')

interface Cached extends BackdropImage {
  scope: string
  version: string
}

type Store = Pick<Storage, 'getItem' | 'setItem'>
const local = (): Store | undefined => (typeof localStorage === 'undefined' ? undefined : localStorage)

/** 本地缓存的自定义背景图（只存一张：范围 + 版本一致才用）。 */
export function readImageCache(scope: string, version: string | undefined, store = local()): BackdropImage | undefined {
  try {
    const v = JSON.parse(store?.getItem(IMAGE_CACHE_KEY) ?? 'null') as Cached | null
    if (v && v.scope === scope && (!version || v.version === version) && typeof v.dataUri === 'string') {
      return { dataUri: v.dataUri, stats: v.stats }
    }
  } catch {}
  return undefined
}

export function writeImageCache(scope: string, img: UiBackgroundImage, store = local()): void {
  if (!img.dataUri || !img.version) return
  try {
    store?.setItem(
      IMAGE_CACHE_KEY,
      JSON.stringify({ scope, version: img.version, dataUri: img.dataUri, stats: img.stats } satisfies Cached),
    )
  } catch {
    // 超出本地存储配额时只是下次多下载一次
  }
}

export const backgroundImageKey = (scope: string) => ['platform.ui.background.get', scope] as const

/** 自定义背景图：先用本地缓存（版本一致），再向服务端读取（ADR-437）。scope 为空时不读。 */
export function useBackgroundImage(scope: 'me' | 'site' | undefined, version?: string) {
  const client = useApiClient()
  const cached = scope ? readImageCache(scope, version) : undefined
  const q = useQuery({
    queryKey: backgroundImageKey(scope ?? 'none'),
    enabled: !!scope && !cached,
    staleTime: Number.POSITIVE_INFINITY,
    queryFn: async ({ signal }) => {
      const out = await client.call<UiBackgroundImage>('platform.ui.background.get', { scope }, { signal })
      if (scope) writeImageCache(scope, out)
      return out
    },
  })
  if (cached) return cached
  const d = q.data
  return d?.dataUri ? { dataUri: d.dataUri, stats: d.stats } : undefined
}
