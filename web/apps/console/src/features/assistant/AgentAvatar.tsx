// 助理头像与人设查询（第 21.14.1 节，ADR-256）：预置头像 = 图标 + 配色；上传头像 = 图片；未设置 = 罗盘。

import {
  BulbOutlined,
  CoffeeOutlined,
  CompassOutlined,
  RobotOutlined,
  RocketOutlined,
  SmileOutlined,
  StarOutlined,
  SunOutlined,
} from '@ant-design/icons'
import { useQuery } from '@tanstack/react-query'
import {
  AGENT_PROFILE_KEY,
  type AgentProfile,
  type AvatarPreset,
  avatarPresetKey,
  getAgentProfile,
} from '@zeokeel/api-client'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, type TokenPath } from '@zeokeel/ui'
import type { ComponentType } from 'react'

const PRESETS: Record<AvatarPreset, { Icon: ComponentType; tone: 'blue' | 'green' | 'orange' | 'purple' | 'red' }> = {
  compass: { Icon: CompassOutlined, tone: 'blue' },
  robot: { Icon: RobotOutlined, tone: 'purple' },
  bulb: { Icon: BulbOutlined, tone: 'orange' },
  rocket: { Icon: RocketOutlined, tone: 'red' },
  star: { Icon: StarOutlined, tone: 'orange' },
  sun: { Icon: SunOutlined, tone: 'green' },
  coffee: { Icon: CoffeeOutlined, tone: 'purple' },
  smile: { Icon: SmileOutlined, tone: 'blue' },
}

/** 员工本人的助理设置（名字、头像、守则、记忆开关）；失败时调用方按默认显示。 */
export function useAgentProfile() {
  const client = useApiClient()
  return useQuery<AgentProfile>({
    queryKey: AGENT_PROFILE_KEY,
    staleTime: 60_000,
    retry: false,
    queryFn: ({ signal }) => getAgentProfile(client, { signal }),
  })
}

/** 助理头像：avatar 为 preset:<key> 时画图标，data:image 时画图片，其余画默认罗盘。 */
export function AgentAvatar({ avatar, size = 28, label }: { avatar?: string; size?: number; label?: string }) {
  const img = avatar?.startsWith('data:image/') ? avatar : undefined
  const preset = PRESETS[avatarPresetKey(avatar) ?? 'compass']
  const common = {
    width: size,
    height: size,
    borderRadius: '50%',
    flex: 'none' as const,
    display: 'inline-flex',
    alignItems: 'center',
    justifyContent: 'center',
    overflow: 'hidden',
  }
  if (img) {
    return (
      <img
        src={img}
        alt={label ?? ''}
        data-zk="agent-avatar"
        data-avatar="image"
        style={{ ...common, objectFit: 'cover' }}
      />
    )
  }
  const { Icon, tone } = preset
  const style = {
    ...common,
    background: cssVar(`status.${tone}.bg` as TokenPath),
    color: cssVar(`status.${tone}.fg` as TokenPath),
    fontSize: Math.round(size * 0.55),
  }
  const kind = avatarPresetKey(avatar) ?? 'default'
  if (label) {
    return (
      <span role="img" aria-label={label} data-zk="agent-avatar" data-avatar={kind} style={style}>
        <Icon />
      </span>
    )
  }
  return (
    <span aria-hidden="true" data-zk="agent-avatar" data-avatar={kind} style={style}>
      <Icon />
    </span>
  )
}

export const AVATAR_PRESET_KEYS = Object.keys(PRESETS) as AvatarPreset[]
