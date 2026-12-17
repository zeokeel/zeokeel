// 部署环境标识（ADR-097）：platform.deployment.info 的 envLabel / envColor 显示在控制台与应用站点顶栏，
// 让开发、测试、正式三套部署一眼可辨，防止在错误的环境中操作。

import { useQuery } from '@tanstack/react-query'
import type { DeploymentInfo } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { Tag } from 'antd'

/** 未设置颜色时的默认标签颜色。 */
const DEFAULT_COLOR = 'orange'

export function DeploymentTagView({ info }: { info?: DeploymentInfo | undefined }) {
  const { t } = useTranslation()
  const label = info?.envLabel?.trim()
  if (!label) return null
  return (
    <Tag
      color={info?.envColor || DEFAULT_COLOR}
      data-zk="deployment-env"
      title={t('release.envBadge', { label })}
      aria-label={t('release.envBadge', { label })}
      style={{ marginInlineEnd: 0, flex: 'none' }}
    >
      {label}
    </Tag>
  )
}

/** 读取本部署的环境标识（每次会话读取一次）。 */
export function useDeploymentInfo() {
  const client = useApiClient()
  return useQuery({
    queryKey: ['platform.deployment.info'],
    queryFn: ({ signal }) => client.call<DeploymentInfo>('platform.deployment.info', {}, { signal }),
    staleTime: Number.POSITIVE_INFINITY,
    retry: false,
  })
}

/** 顶栏中的部署环境标识。 */
export function DeploymentTag() {
  const q = useDeploymentInfo()
  return <DeploymentTagView info={q.data} />
}
