import type { AppItem, FederationServer } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, px, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Col, Row, Space, Tag, Typography } from 'antd'
import {
  analyzeEffective,
  type EffectiveLayer,
  type McpGrantEffectiveOutput,
  stageTone,
  targetInfo,
  toolFilterSummary,
} from '../mcpGrant.ts'
import { filterSummaryText, stageLabel, subjectNameOf, subjectTypeLabel, targetText } from './parts.tsx'

// ---------- 有效权限预览结果卡 ----------

/**
 * 有效权限预览结果（第 20.6.7 节）：最终生效阶段 + 三层来源（标出最严层）+ 命中的授权来源（为什么）+ 合并后的工具限制。
 * 只展示业务语言，不出现原始 userId / grant JSON / 能力 ID。
 */
export function EffectiveResultView({
  result,
  userName,
  apps,
  servers,
}: {
  result: McpGrantEffectiveOutput
  userName?: string | null
  apps?: readonly Pick<AppItem, 'key' | 'name'>[]
  servers?: readonly Pick<FederationServer, 'prefix' | 'title'>[]
}) {
  const { t } = useTranslation()
  const a = analyzeEffective(result)
  const target = targetText(targetInfo(result.target, apps, servers), t)
  const hidden = result.hiddenMatches ?? 0
  const totalMatches = result.matches.length + hidden
  const toolSummary = toolFilterSummary({ allow: result.allow, deny: result.deny })
  const layerNames = a.strictest.map((k) => `「${t(`mcp.preview.layer.${k}`)}」`).join('、')
  const why = a.noMatches
    ? t('mcp.preview.whyNoGrant')
    : a.targetKind === 'ext'
      ? t('mcp.preview.whyExt')
      : t('mcp.preview.whyStrictest', { layers: layerNames })
  const appStatus =
    a.targetKind === 'app' && result.appStatus && result.appStatus !== 'active'
      ? t(`system.appStatus.${result.appStatus}`, { defaultValue: t('mcp.unknownStatus') })
      : undefined
  const layerHint = (l: EffectiveLayer): string => {
    if (l.key === 'app') {
      if (l.applicable) return t('mcp.preview.layerAppHint')
      return a.targetKind === 'ext' ? t('mcp.preview.layerExtNotApplicable') : t('mcp.preview.layerUnset')
    }
    if (l.key === 'client') {
      if (l.applicable) return t('mcp.preview.layerClientHint')
      return a.targetKind === 'ext' ? t('mcp.preview.layerExtNotApplicable') : t('mcp.preview.layerClientUnset')
    }
    return totalMatches > 0 ? t('mcp.preview.layerGrantHint', { count: totalMatches }) : t('mcp.preview.layerGrantNone')
  }
  return (
    <Space orientation="vertical" size={tokens.space[4]} style={{ width: '100%' }} data-zk="effective-result">
      {appStatus && (
        <Alert
          type="warning"
          showIcon
          data-zk="app-status-warn"
          title={t('mcp.preview.appStatusWarn', { status: appStatus })}
        />
      )}
      <div
        data-zk="effective-summary"
        style={{
          padding: tokens.space[4],
          borderRadius: tokens.radius.card,
          border: `solid ${cssVar('color.border')}`,
          borderWidth: 1,
          background: cssVar('color.bgLayout'),
        }}
      >
        <div
          style={{
            fontSize: tokens.font.size.xs,
            color: cssVar('color.textTertiary'),
            lineHeight: px(tokens.font.lineHeight.xs),
          }}
        >
          {t('mcp.preview.finalStage')}
        </div>
        <div
          style={{
            display: 'flex',
            flexWrap: 'wrap',
            alignItems: 'center',
            gap: tokens.space[2],
            marginTop: tokens.space[1],
          }}
        >
          <span
            style={{
              fontSize: tokens.font.size.base,
              fontWeight: tokens.font.weight.medium,
              color: cssVar('color.text'),
              lineHeight: px(tokens.font.lineHeight.base),
            }}
          >
            {userName
              ? t('mcp.preview.resultFor', { user: userName, target })
              : t('mcp.preview.resultForTarget', { target })}
          </span>
          <StatusTag tone={stageTone(a.effective)} data-zk="effective-stage">
            {stageLabel(t, a.effective)}
          </StatusTag>
        </div>
        <div
          data-zk="effective-why"
          style={{
            marginTop: tokens.space[1],
            color: cssVar('color.textSecondary'),
            fontSize: tokens.font.size.xs,
            lineHeight: px(tokens.font.lineHeight.xs),
          }}
        >
          {why}
        </div>
      </div>

      <div data-zk="effective-layers">
        <Row gutter={[tokens.space[3], tokens.space[3]]}>
          {a.layers.map((l) => (
            <Col key={l.key} xs={24} md={8}>
              <div
                data-zk="effective-layer"
                data-layer={l.key}
                style={{
                  height: '100%',
                  boxSizing: 'border-box',
                  display: 'flex',
                  flexDirection: 'column',
                  gap: tokens.space[2],
                  padding: tokens.space[3],
                  borderRadius: tokens.radius.card,
                  border: `solid ${l.strictest ? cssVar('color.primary') : cssVar('color.border')}`,
                  borderWidth: 1,
                  background: l.strictest ? cssVar('color.primaryBgSubtle') : cssVar('color.bgContainer'),
                }}
              >
                <div
                  style={{
                    display: 'flex',
                    flexWrap: 'wrap',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    gap: tokens.space[2],
                  }}
                >
                  <span
                    style={{
                      fontSize: tokens.font.size.base,
                      fontWeight: tokens.font.weight.medium,
                      color: cssVar('color.text'),
                    }}
                  >
                    {t(`mcp.preview.layer.${l.key}`)}
                  </span>
                  {l.strictest && (
                    <StatusTag tone="accent" data-zk="strictest-tag">
                      {t('mcp.preview.strictest')}
                    </StatusTag>
                  )}
                </div>
                <div>
                  {l.stage ? (
                    <StatusTag tone={stageTone(l.stage)} data-zk="layer-stage">
                      {stageLabel(t, l.stage)}
                    </StatusTag>
                  ) : (
                    <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
                      {layerHint(l)}
                    </Typography.Text>
                  )}
                </div>
                {l.stage && (
                  <div
                    style={{
                      color: cssVar('color.textTertiary'),
                      fontSize: tokens.font.size.xs,
                      lineHeight: px(tokens.font.lineHeight.xs),
                    }}
                  >
                    {layerHint(l)}
                  </div>
                )}
              </div>
            </Col>
          ))}
        </Row>
      </div>

      <div
        data-zk="effective-tools"
        style={{
          display: 'flex',
          flexWrap: 'wrap',
          alignItems: 'center',
          gap: tokens.space[2],
          padding: tokens.space[3],
          borderRadius: tokens.radius.card,
          border: `solid ${cssVar('color.border')}`,
          borderWidth: 1,
          background: cssVar('color.bgContainer'),
        }}
      >
        <span
          style={{
            fontSize: tokens.font.size.base,
            fontWeight: tokens.font.weight.medium,
            color: cssVar('color.text'),
          }}
        >
          {t('mcp.preview.tools')}
        </span>
        <span data-zk="effective-tool-summary" style={{ color: cssVar('color.text') }}>
          {filterSummaryText(t, toolSummary)}
        </span>
        {toolSummary.kind === 'noneAllowed' && (
          <Typography.Text type="danger" data-zk="none-allowed-warn">
            {t('mcp.preview.toolsNoneAllowedWarn')}
          </Typography.Text>
        )}
      </div>

      <div data-zk="effective-matches">
        <div
          style={{
            fontSize: tokens.font.size.base,
            fontWeight: tokens.font.weight.medium,
            color: cssVar('color.text'),
            marginBottom: tokens.space[2],
          }}
        >
          {t('mcp.preview.matches')}
        </div>
        {result.matches.length === 0 ? (
          <Typography.Text type="secondary" data-zk="no-visible-matches">
            {a.noMatches ? t('mcp.preview.noMatches') : t('mcp.preview.onlyHiddenMatches')}
          </Typography.Text>
        ) : (
          <div style={{ display: 'flex', flexDirection: 'column' }}>
            {result.matches.map((m) => {
              const filter = toolFilterSummary(m.toolFilter)
              const scope =
                m.app === null ? t('mcp.preview.matchAllTarget') : targetText(targetInfo(m.app, apps, servers), t)
              return (
                <div
                  key={m.id}
                  data-zk="effective-match"
                  style={{
                    display: 'flex',
                    flexWrap: 'wrap',
                    alignItems: 'center',
                    gap: tokens.space[2],
                    padding: `${px(tokens.space[2])} 0`,
                    borderTop: `solid ${cssVar('color.split')}`,
                    borderTopWidth: 1,
                  }}
                >
                  <Tag>{subjectTypeLabel(t, m.subjectType)}</Tag>
                  <span style={{ color: cssVar('color.text') }}>{subjectNameOf(t, m)}</span>
                  {m.subjectType === 'department' && m.includeSubDepartments && (
                    <StatusTag tone="accent">{t('mcp.includeSubTag')}</StatusTag>
                  )}
                  <span
                    style={{
                      color: cssVar('color.textSecondary'),
                      fontSize: tokens.font.size.xs,
                      lineHeight: px(tokens.font.lineHeight.xs),
                    }}
                  >
                    {t('mcp.preview.matchScope', { target: scope })}
                  </span>
                  <StatusTag tone={stageTone(m.maxStage)}>
                    {t('mcp.preview.matchStage', { stage: stageLabel(t, m.maxStage) })}
                  </StatusTag>
                  {filter.kind !== 'unlimited' && (
                    <span
                      style={{
                        color: cssVar('color.textSecondary'),
                        fontSize: tokens.font.size.xs,
                        lineHeight: px(tokens.font.lineHeight.xs),
                      }}
                    >
                      {t('mcp.preview.matchTools', { summary: filterSummaryText(t, filter) })}
                    </span>
                  )}
                </div>
              )
            })}
          </div>
        )}
        {hidden > 0 && (
          <div
            data-zk="hidden-matches"
            style={{
              marginTop: tokens.space[2],
              padding: `${px(tokens.space[2])} ${px(tokens.space[3])}`,
              borderRadius: tokens.radius.control,
              background: cssVar('color.bgLayout'),
              color: cssVar('color.textSecondary'),
              fontSize: tokens.font.size.xs,
              lineHeight: px(tokens.font.lineHeight.xs),
            }}
          >
            {t('mcp.preview.hiddenMatches', { count: hidden })}
          </div>
        )}
      </div>
    </Space>
  )
}
