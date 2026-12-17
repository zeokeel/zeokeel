// MCP 接入入口（第 10.10.2 节，ADR-105）：地址展示与复制、个人 "连接 AI 助手" 视图、平台管理的接入地址卡片。
import { useTranslation } from '@zeokeel/i18n'
import { CopyButton, cssVar, px, Section, type StatusColor, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Tabs, Typography } from 'antd'
import type { ReactNode } from 'react'
import { Link } from 'react-router'
import { useDeploymentInfo } from './DeploymentTag.tsx'
import { claudeCodeCommand, type McpAppEndpoint, mcpClientConfig, mcpEndpoints, siteBase } from './mcpConnect.ts'
import { ForTechnicians } from './PageGuide.tsx'

/** 站点地址：platform.deployment.info 的 publicUrl（server.public_url），旧后端或未返回时取当前页面 origin。 */
export function useSiteBase(): string {
  const info = useDeploymentInfo()
  return siteBase(info.data?.publicUrl, typeof window === 'undefined' ? '' : window.location.origin)
}

/** 一个地址：等宽字体的地址框 + 复制按钮；prominent 用于页面主地址。 */
export function McpAddress({ url, zk, prominent }: { url: string; zk?: string; prominent?: boolean }) {
  const { t } = useTranslation()
  return (
    <div data-zk={zk} style={{ display: 'flex', gap: tokens.space[2], alignItems: 'stretch', minWidth: 0 }}>
      <code
        data-zk="mcp-url"
        style={{
          flex: 1,
          minWidth: 0,
          display: 'flex',
          alignItems: 'center',
          padding: `0 ${px(tokens.space[3])}`,
          minHeight: prominent ? tokens.control.heightLG : tokens.control.heightSM,
          borderRadius: tokens.radius.control,
          border: `solid ${cssVar('color.border')}`,
          borderWidth: 1,
          background: prominent ? cssVar('color.primaryBgSubtle') : cssVar('color.bgLayout'),
          fontFamily: tokens.font.familyMono,
          fontSize: prominent ? tokens.font.size.base : tokens.font.size.xs,
          color: cssVar('color.text'),
          overflowWrap: 'anywhere',
        }}
      >
        {url}
      </code>
      <CopyButton
        text={url}
        label={t('mcpConnect.copy')}
        action="copy"
        variant="text"
        copiedLabel={t('mcpConnect.copied')}
        failedLabel={t('mcpConnect.copyFailed')}
        resetMs={2000}
        {...(prominent ? { style: { minHeight: tokens.control.heightLG } } : {})}
      />
    </div>
  )
}

/** 代码片段：等宽字体、右上角复制。 */
function Snippet({ code, zk }: { code: string; zk?: string }) {
  const { t } = useTranslation()
  return (
    <div
      data-zk={zk}
      style={{
        borderRadius: tokens.radius.control,
        border: `solid ${cssVar('color.border')}`,
        borderWidth: 1,
        background: cssVar('color.bgLayout'),
        overflow: 'hidden',
      }}
    >
      <div
        style={{
          display: 'flex',
          justifyContent: 'flex-end',
          padding: `${px(tokens.space[1])} ${px(tokens.space[2])}`,
          borderBottom: `solid ${cssVar('color.split')}`,
          borderBottomWidth: 1,
          background: cssVar('color.bgContainer'),
        }}
      >
        <CopyButton
          text={code}
          label={t('mcpConnect.copy')}
          action="copy"
          variant="text"
          copiedLabel={t('mcpConnect.copied')}
          failedLabel={t('mcpConnect.copyFailed')}
          resetMs={2000}
        />
      </div>
      <pre
        style={{
          margin: 0,
          padding: `${px(tokens.space[3])} ${px(tokens.space[4])}`,
          whiteSpace: 'pre',
          overflowX: 'auto',
          fontFamily: tokens.font.familyMono,
          fontSize: tokens.font.size.xs,
          lineHeight: px(tokens.font.lineHeight.xs),
          color: cssVar('color.text'),
        }}
      >
        {code}
      </pre>
    </div>
  )
}

/** 接入阶段标签的颜色：只读为蓝、写入需确认为橙、可写入为绿。 */
const STAGE_COLOR: Record<'readonly' | 'write_confirm' | 'write', StatusColor> = {
  readonly: 'blue',
  write_confirm: 'orange',
  write: 'green',
}

const hint = { color: cssVar('color.textSecondary'), margin: 0 } as const

/** 一行：名称（与说明）在左，地址在右；窄屏时上下排列。 */
function EndpointRow({ title, desc, tag, url }: { title: ReactNode; desc?: ReactNode; tag?: ReactNode; url: string }) {
  return (
    <div
      data-zk="mcp-endpoint"
      style={{
        display: 'flex',
        flexWrap: 'wrap',
        gap: tokens.space[3],
        alignItems: 'center',
        padding: `${px(tokens.space[3])} 0`,
        borderBottom: `solid ${cssVar('color.split')}`,
        borderBottomWidth: 1,
      }}
    >
      <div style={{ flexGrow: 1, flexShrink: 1, flexBasis: 200, minWidth: 0 }}>
        <Typography.Text strong>{title}</Typography.Text>
        {tag && <span style={{ marginInlineStart: tokens.space[2] }}>{tag}</span>}
        {desc && <div style={{ ...hint, fontSize: tokens.font.size.xs }}>{desc}</div>}
      </div>
      <div style={{ flexGrow: 2, flexShrink: 1, flexBasis: 360, minWidth: 0 }}>
        <McpAddress url={url} />
      </div>
    </div>
  )
}

/** 个人设置 "连接 AI 助手" 的内容：聚合地址、接入步骤、配置示例、单独连接的端点。 */
export function McpConnectView({
  base,
  apps,
  techLabel,
}: {
  base: string
  apps: readonly McpAppEndpoint[]
  /** 给出时把配置片段与单独端点折叠在 "给技术人员" 中（ADR-236）。 */
  techLabel?: string
}) {
  const { t } = useTranslation()
  const e = mcpEndpoints(base)
  const steps = [t('mcpConnect.step1'), t('mcpConnect.step2'), t('mcpConnect.step3')]
  const technical = (
    <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.layout.cardGap }}>
      <Section title={t('mcpConnect.config')}>
        <Tabs
          size="small"
          items={[
            {
              key: 'json',
              label: t('mcpConnect.configJson'),
              forceRender: true,
              children: (
                <>
                  <p style={{ ...hint, marginBottom: tokens.space[2] }}>{t('mcpConnect.configJsonHint')}</p>
                  <Snippet code={mcpClientConfig(e.aggregate)} zk="mcp-config-json" />
                </>
              ),
            },
            {
              key: 'cli',
              label: t('mcpConnect.configCli'),
              forceRender: true,
              children: (
                <>
                  <p style={{ ...hint, marginBottom: tokens.space[2] }}>{t('mcpConnect.configCliHint')}</p>
                  <Snippet code={claudeCodeCommand(e.aggregate)} zk="mcp-config-cli" />
                </>
              ),
            },
            {
              key: 'token',
              label: t('mcpConnect.configToken'),
              forceRender: true,
              children: (
                <>
                  <p style={{ ...hint, marginBottom: tokens.space[2] }}>{t('mcpConnect.configTokenHint')}</p>
                  <Snippet code={mcpClientConfig(e.aggregate, t('mcpConnect.tokenPlaceholder'))} />
                  <div style={{ marginTop: tokens.space[2] }}>
                    <Link to="/me/api-tokens" data-action="create-token">
                      {t('mcpConnect.createToken')}
                    </Link>
                  </div>
                </>
              ),
            },
          ]}
        />
        <p style={{ ...hint, marginTop: tokens.space[3] }}>{t('mcpConnect.configUi')}</p>
      </Section>

      <Section title={t('mcpConnect.more')}>
        <p style={hint}>{t('mcpConnect.moreHint')}</p>
        <EndpointRow title={t('mcpConnect.platform')} desc={t('mcpConnect.platformHint')} url={e.platform} />
        {apps.map((a) => (
          <EndpointRow
            key={a.key}
            title={a.name}
            url={a.url}
            tag={
              a.stage && a.stage !== 'off' ? (
                <span data-zk="mcp-stage">
                  <StatusTag value={a.stage} color={STAGE_COLOR[a.stage]} label={t(`mcpConnect.stageTag.${a.stage}`)} />
                </span>
              ) : undefined
            }
          />
        ))}
        {apps.length === 0 && <p style={{ ...hint, paddingTop: tokens.space[3] }}>{t('mcpConnect.noApps')}</p>}
      </Section>
    </div>
  )
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.layout.cardGap }}>
      <Section title={t('mcpConnect.address')}>
        <McpAddress url={e.aggregate} zk="mcp-aggregate" prominent />
        <p style={{ ...hint, marginTop: tokens.space[2] }}>{t('mcpConnect.addressHint')}</p>
        <ol
          aria-label={t('mcpConnect.steps')}
          style={{
            margin: `${px(tokens.space[4])} 0 0`,
            paddingInlineStart: tokens.space[5],
            display: 'flex',
            flexDirection: 'column',
            gap: tokens.space[1],
          }}
        >
          {steps.map((s) => (
            <li key={s}>{s}</li>
          ))}
        </ol>
      </Section>

      {techLabel ? <ForTechnicians label={techLabel}>{technical}</ForTechnicians> : technical}
      <Alert
        type="info"
        showIcon
        title={
          <>
            {t('mcpConnect.safety')} <Link to="/me/consents">{t('mcpConnect.consents')}</Link>
          </>
        }
      />
    </div>
  )
}

/** 平台管理（OAuth 客户端页）：聚合地址、平台端点与客户端策略说明。 */
export function McpAdminCard({ base }: { base: string }) {
  const { t } = useTranslation()
  const e = mcpEndpoints(base)
  return (
    <div data-zk="mcp-admin" style={{ marginBottom: tokens.layout.cardGap }}>
      <Section title={t('mcpConnect.admin.title')} extra={<Link to="/me/mcp">{t('mcpConnect.admin.guide')}</Link>}>
        <McpAddress url={e.aggregate} zk="mcp-aggregate" prominent />
        <p style={{ ...hint, marginTop: tokens.space[2] }}>{t('mcpConnect.admin.hint')}</p>
        <EndpointRow title={t('mcpConnect.admin.platform')} desc={t('mcpConnect.platformHint')} url={e.platform} />
        <p style={{ ...hint, marginTop: tokens.space[3] }}>{t('mcpConnect.admin.policy')}</p>
      </Section>
    </div>
  )
}
