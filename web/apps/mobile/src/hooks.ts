import { type CelEnv, useApiClient, useCapabilitySet, useCelEnv, useManifest, usePicker } from '@zeokeel/renderer'
import type { PickerSource } from '@zeokeel/ui'

export type { CelEnv }

/** 当前用户在应用中可调用的能力 ID（/api/capabilities，第 12.1 节第 4 条）。 */
export function useCapabilities(app: string): ReadonlySet<string> | undefined {
  return useCapabilitySet(useApiClient(), app)
}

/** 应用页面的公共数据：manifest、能力集合、CEL 环境、选择器数据来源。 */
export function useAppScope(app: string) {
  const client = useApiClient()
  const manifest = useManifest(app)
  const caps = useCapabilities(app)
  const env = useCelEnv(manifest.data)
  const picker: PickerSource | undefined = usePicker(client, app, manifest.data)
  return { client, manifest, caps, env, picker }
}
