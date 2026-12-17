import type { AppItem, FederationServer } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { Input, Select, Space } from 'antd'
import {
  MANUAL_TARGET,
  type McpGrantItem,
  type TargetChoice,
  type TargetInfo,
  type ToolFilterSummary,
  targetInfo,
} from '../mcpGrant.ts'

type TFunc = ReturnType<typeof useTranslation>['t']

/** 主体类型的业务名称（未知类型用通用 "授权对象"，不展示内部枚举值）。 */
function subjectTypeLabel(t: TFunc, type: string): string {
  return type === 'user' || type === 'group' || type === 'department' ? t(`subject.${type}`) : t('mcp.subject')
}

function subjectNameOf(t: TFunc, g: Pick<McpGrantItem, 'subjectName'>): string {
  return g.subjectName.trim() || t('mcp.unknownSubject')
}

/** 阶段用业务语言（禁止 / 只读 / 写需确认 / 可写入），不显示 off / readonly 等原始值。 */
function stageLabel(t: TFunc, stage: string): string {
  return stage === 'off' || stage === 'readonly' || stage === 'write_confirm' || stage === 'write'
    ? t(`mcp.stage.${stage}`)
    : t('mcp.unknownStage')
}

function targetText(info: TargetInfo, t: TFunc): string {
  if (info.kind === 'all') return t('mcp.targetAll')
  if (info.kind === 'app') return info.known ? info.name : t('mcp.appFallback', { key: info.key })
  return info.name ?? t('mcp.extFallback', { prefix: info.prefix })
}

/** 工具限制摘要（列表与预览共用）：不限 / 不允许任何工具 / 仅允许 N 个 / 禁止 N 个 / 两者都有。 */
function filterSummaryText(t: TFunc, summary: ToolFilterSummary): string {
  switch (summary.kind) {
    case 'unlimited':
      return t('mcp.filter.unlimited')
    case 'noneAllowed':
      return t('mcp.filter.noneAllowed')
    case 'allow':
      return summary.deny > 0
        ? t('mcp.filter.allowAndDeny', { allow: summary.allow, deny: summary.deny })
        : t('mcp.filter.allow', { allow: summary.allow })
    case 'deny':
      return t('mcp.filter.deny', { deny: summary.deny })
  }
}

function targetSelectOptions(
  choices: readonly TargetChoice[],
  apps: readonly Pick<AppItem, 'key' | 'name'>[],
  servers: readonly Pick<FederationServer, 'prefix' | 'title'>[],
  t: TFunc,
): Array<{ value: string; label: string }> {
  return choices.map((c) => ({
    value: c.value,
    label:
      c.kind === 'all'
        ? t('mcp.targetAll')
        : c.kind === 'manual'
          ? t('mcp.targetManual')
          : targetText(targetInfo(c.value, apps, servers), t),
  }))
}

/** 目标选择 + 手填外部服务前缀（外部清单不可用 / 分级管理员降级）。 */
function TargetControl({
  id,
  prefixId,
  value,
  onChange,
  manualPrefix,
  onManualPrefixChange,
  choices,
  apps,
  servers,
  placeholder,
  loading,
}: {
  id: string
  prefixId: string
  value: string | undefined
  onChange: (v: string) => void
  manualPrefix: string
  onManualPrefixChange: (v: string) => void
  choices: readonly TargetChoice[]
  apps: readonly Pick<AppItem, 'key' | 'name'>[]
  servers: readonly Pick<FederationServer, 'prefix' | 'title'>[]
  placeholder: string
  loading?: boolean
}) {
  const { t } = useTranslation()
  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      <Select
        id={id}
        style={{ width: '100%' }}
        value={value}
        onChange={(v: string) => onChange(v)}
        options={targetSelectOptions(choices, apps, servers, t)}
        placeholder={placeholder}
        showSearch
        optionFilterProp="label"
        loading={loading}
      />
      {value === MANUAL_TARGET && (
        <Input
          id={prefixId}
          aria-label={t('mcp.extPrefix')}
          addonBefore="ext:"
          value={manualPrefix}
          onChange={(e) => onManualPrefixChange(e.target.value)}
          placeholder={t('mcp.extPrefixPlaceholder')}
        />
      )}
    </Space>
  )
}

export {
  filterSummaryText,
  stageLabel,
  subjectNameOf,
  subjectTypeLabel,
  TargetControl,
  type TFunc,
  targetSelectOptions,
  targetText,
}
