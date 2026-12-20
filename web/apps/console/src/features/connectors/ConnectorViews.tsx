// 连接器与企业应用的展示组件（第 23.5.7.2、23.5.7.3、23.5.7.5 节）：只接收数据与回调，便于测试与桌面 / 抽屉复用。

import { CheckCircleFilled, CloseCircleFilled, CopyOutlined, ExportOutlined } from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, EmptyState, hairline, px, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Button, Collapse, QRCode, Switch, Typography } from 'antd'
import type { CSSProperties, ReactNode } from 'react'
import { Link } from 'react-router'
import { useDateTime } from '../../shared/datetime.ts'
import {
  type AuthPrompt,
  type AuthStatus,
  appCredentialFromLogin,
  appCredentialPath,
  authCountdown,
  type CatalogItem,
  type ConnectorAction,
  type ConnectorCard,
  type ConnectorDetail,
  cardPrimary,
  grantMode,
  initialOf,
  type ReachCheck,
  statusTone,
} from './connectors.ts'

const P = 'connectorsPage'
const C = 'integrationsPage.catalog'

const muted: CSSProperties = { color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }

const TONE_DOT: Record<string, string> = {
  success: cssVar('color.success'),
  warning: cssVar('color.warning'),
  error: cssVar('color.error'),
  neutral: cssVar('color.textDisabled'),
}

/** 连接器图标：包内 icon.svg（<img>，不内联执行），没有时用首字。 */
export function ConnectorIcon({ title, iconData, size = 36 }: { title: string; iconData: string; size?: number }) {
  // 小尺寸（输入框工具行 20px、菜单行 22px）用 6px 圆角与 12px 首字，logo 占 16–18px；大卡片（32/36/44）照旧
  const small = size <= 24
  const box: CSSProperties = {
    width: size,
    height: size,
    flex: 'none',
    borderRadius: small ? 6 : tokens.radius.card,
    display: 'inline-flex',
    alignItems: 'center',
    justifyContent: 'center',
    background: cssVar('color.fillHover'),
    color: cssVar('color.text'),
    fontWeight: tokens.font.weight.semibold,
    fontSize: small ? tokens.font.size.xs : undefined,
    overflow: 'hidden',
  }
  return (
    <span style={box} aria-hidden="true">
      {iconData.startsWith('data:image/') ? (
        // 包内 logo 在圆角方块里尽量铺满（原先 size-8 在 20px 图标里只有 12px，认不出是哪个系统）
        <img src={iconData} alt="" width={size - 4} height={size - 4} style={{ objectFit: 'contain' }} />
      ) : (
        initialOf(title)
      )}
    </span>
  )
}

/** 状态点 + 固定文案。 */
export function StatusDot({ status, text }: { status: ConnectorCard['status']; text: string }) {
  return (
    <span
      data-zk="connector-status"
      data-status={status}
      style={{ display: 'inline-flex', alignItems: 'center', gap: tokens.space[2] }}
    >
      <span
        aria-hidden="true"
        style={{ width: 8, height: 8, borderRadius: '50%', background: TONE_DOT[statusTone(status)], flex: 'none' }}
      />
      <span style={{ fontSize: tokens.font.size.base, color: cssVar('color.textSecondary') }}>{text}</span>
    </span>
  )
}

/** 卡片框（白底、细边框、圆角；管理员未开通时灰色）。 */
export function CardFrame({
  children,
  zk,
  mutedCard,
  id,
  highlight,
  extra,
}: {
  children: ReactNode
  zk: string
  mutedCard?: boolean
  id?: string
  highlight?: boolean
  extra?: Record<string, string>
}) {
  return (
    <div
      id={id}
      data-zk={zk}
      data-muted={mutedCard ? 'true' : undefined}
      {...extra}
      style={{
        border: hairline(highlight ? cssVar('color.primary') : cssVar('color.border')),
        boxShadow: highlight ? `0 0 0 ${px(2)} ${cssVar('color.primaryBgSubtle')}` : undefined,
        borderRadius: tokens.radius.card,
        background: mutedCard ? cssVar('color.bgLayout') : cssVar('color.bgContainer'),
        padding: px(tokens.space[4]),
        display: 'flex',
        flexDirection: 'column',
        gap: tokens.space[2],
        minWidth: 0,
        opacity: mutedCard ? 0.85 : 1,
      }}
    >
      {children}
    </div>
  )
}

/** 连接器卡片（五种状态，文案固定，第 23.5.7.2 节）。 */
export function ConnectorCardView({
  card,
  onAction,
  onToggle,
  busy,
}: {
  card: ConnectorCard
  onAction: (a: ConnectorAction) => void
  onToggle?: ((on: boolean) => void) | undefined
  busy?: boolean
}) {
  const { t } = useTranslation()
  const fmt = useDateTime()
  const primary = cardPrimary(card)
  const off = card.status === 'not_enabled'
  return (
    <CardFrame zk="connector-card" mutedCard={off} extra={{ 'data-name': card.name, 'data-status': card.status }}>
      <div style={{ display: 'flex', alignItems: 'flex-start', gap: tokens.space[3] }}>
        <ConnectorIcon title={card.title} iconData={card.iconData} />
        <div style={{ flex: 1, minWidth: 0 }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], flexWrap: 'wrap' }}>
            <Typography.Text strong style={{ fontSize: tokens.font.size.md }}>
              {card.title}
            </Typography.Text>
            <StatusDot status={card.status} text={card.statusText} />
          </div>
          {card.hint && (
            <div data-zk="connector-hint" style={{ ...muted, marginTop: tokens.space[1] }}>
              {card.hint}
            </div>
          )}
        </div>
      </div>
      {!off && card.abilities.length > 0 && (
        <div style={{ fontSize: tokens.font.size.base }}>{card.abilities.join(' · ')}</div>
      )}
      {/* 随连接器提供的技能（ADR-419）：生效时说明条数；没生效时给出授权后生效的提示 */}
      {!off && (card.skills?.length ?? 0) > 0 && (
        <div data-zk="connector-skills-note" style={muted}>
          {card.skillsActive ? t(`${P}.skills`, { count: card.skills?.length ?? 0 }) : card.skillsHint}{' '}
          <Link to="/assistant/skills" data-action="connector-skills-view">
            {t(`${P}.skillsLink`)}
          </Link>
        </div>
      )}
      {!off && card.status === 'available' && (
        <div style={muted}>
          {card.lastUsedAt ? t(`${P}.lastUsed`, { time: fmt(card.lastUsedAt) }) : t(`${P}.neverUsed`)}
        </div>
      )}
      {!off && (
        <div
          style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], flexWrap: 'wrap', marginTop: 'auto' }}
        >
          {primary !== 'detail' && primary !== 'none' && (
            <Button
              type="primary"
              size="small"
              loading={busy}
              data-action={`connector-${primary}`}
              onClick={() => onAction(primary)}
            >
              {t(`${P}.actions.${primary}`)}
            </Button>
          )}
          <Button size="small" data-action="connector-detail" onClick={() => onAction('detail')}>
            {card.status === 'error' ? t(`${P}.actions.reason`) : t(`${P}.actions.detail`)}
          </Button>
          {onToggle && card.status === 'available' && (
            <span
              style={{
                marginLeft: 'auto',
                display: 'inline-flex',
                alignItems: 'center',
                gap: tokens.space[2],
                ...muted,
              }}
            >
              <Switch
                size="small"
                data-action="connector-enabled"
                aria-label={`${t(`${P}.enabled`)}：${card.title}`}
                checked={card.enabled}
                disabled={busy}
                onChange={onToggle}
              />
              {t(`${P}.enabled`)}
            </span>
          )}
        </div>
      )}
    </CardFrame>
  )
}

function DetailSection({ title, children, zk }: { title: string; children: ReactNode; zk: string }) {
  return (
    <section data-zk={zk} style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
      <h3 style={{ margin: 0, fontSize: tokens.font.size.base, fontWeight: tokens.font.weight.semibold }}>{title}</h3>
      {children}
    </section>
  )
}

/** 详情抽屉内容：连接方式、能做的事三组、最近 10 次使用、免确认规则、技术信息、断开。 */
export function ConnectorDetailBody({
  detail,
  onDisconnect,
  onRevokeRule,
}: {
  detail: ConnectorDetail
  onDisconnect: () => void
  onRevokeRule?: ((id: string) => void) | undefined
}) {
  const { t } = useTranslation()
  const fmt = useDateTime()
  const d = detail
  const group = (key: 'read' | 'selfWrite' | 'outbound', items: string[]) => (
    <div data-group={key} style={{ display: 'grid', gap: tokens.space[1] }}>
      <div style={{ display: 'flex', gap: tokens.space[2], alignItems: 'baseline', flexWrap: 'wrap' }}>
        <Typography.Text strong>{t(`${P}.detail.${key}`)}</Typography.Text>
        <span style={muted}>{t(`${P}.detail.${key}Hint`)}</span>
      </div>
      <div style={{ fontSize: tokens.font.size.base }}>
        {items.length > 0 ? items.join('、') : t(`${P}.detail.none`)}
      </div>
    </div>
  )
  return (
    <div data-zk="connector-detail" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[5] }}>
      <div style={{ display: 'flex', gap: tokens.space[3], alignItems: 'center' }}>
        <ConnectorIcon title={d.title} iconData={d.iconData} size={44} />
        <div style={{ minWidth: 0 }}>
          <StatusDot status={d.status} text={d.statusText} />
          {d.hint && <div style={muted}>{d.hint}</div>}
        </div>
      </div>
      <DetailSection zk="connector-detail-method" title={t(`${P}.detail.method`)}>
        <div style={{ fontSize: tokens.font.size.base }}>{d.method || d.modeText}</div>
      </DetailSection>
      <DetailSection zk="connector-detail-can" title={t(`${P}.detail.can`)}>
        {group('read', d.groups.read)}
        {group('selfWrite', d.groups.selfWrite)}
        {group('outbound', d.groups.outbound)}
      </DetailSection>
      <DetailSection zk="connector-detail-recent" title={t(`${P}.detail.recent`)}>
        {d.recent.length === 0 ? (
          <EmptyState size="inline" title={t(`${P}.detail.recentEmpty`)} />
        ) : (
          <ul style={{ margin: 0, padding: 0, listStyle: 'none', display: 'grid', gap: tokens.space[1] }}>
            {d.recent.slice(0, 10).map((r) => (
              <li
                key={`${r.at}-${r.summary}`}
                data-zk="connector-recent"
                style={{
                  display: 'flex',
                  gap: tokens.space[2],
                  fontSize: tokens.font.size.base,
                  alignItems: 'baseline',
                }}
              >
                <span style={{ ...muted, flex: 'none' }}>{fmt(r.at)}</span>
                <span style={{ flex: 1, minWidth: 0, overflowWrap: 'anywhere' }}>{r.summary}</span>
                {!r.ok && <StatusTag tone="error">{t(`${P}.detail.failed`)}</StatusTag>}
              </li>
            ))}
          </ul>
        )}
      </DetailSection>
      <DetailSection zk="connector-detail-rules" title={t(`${P}.detail.rules`)}>
        {d.rules.length === 0 ? (
          <div style={muted}>{t(`${P}.detail.rulesEmpty`)}</div>
        ) : (
          d.rules.map((r) => (
            <div key={r.id} style={{ display: 'flex', gap: tokens.space[2], alignItems: 'center' }}>
              <span style={{ flex: 1, minWidth: 0 }}>{r.summary}</span>
              {onRevokeRule && (
                <Button size="small" type="link" onClick={() => onRevokeRule(r.id)}>
                  {t(`${P}.detail.revoke`)}
                </Button>
              )}
            </div>
          ))
        )}
      </DetailSection>
      <Collapse
        size="small"
        ghost
        items={[
          {
            key: 'tech',
            label: t(`${P}.detail.tech`),
            children: (
              <dl
                data-zk="connector-detail-tech"
                style={{ margin: 0, display: 'grid', gap: tokens.space[1], ...muted }}
              >
                <div>
                  {t(`${P}.detail.vendor`)}：{d.tech.vendor}
                </div>
                <div>
                  {t(`${P}.detail.version`)}：{d.tech.version}
                </div>
                <div>
                  {t(`${P}.detail.license`)}：{d.tech.license}
                </div>
                {d.tech.domains.length > 0 && (
                  <div style={{ overflowWrap: 'anywhere' }}>
                    {t(`${P}.detail.domains`)}：{d.tech.domains.join('、')}
                  </div>
                )}
              </dl>
            ),
          },
        ]}
      />
      {d.mode === 'personal' && d.status !== 'not_connected' && d.status !== 'not_enabled' && (
        <div style={{ borderTop: hairline(cssVar('color.split')), paddingTop: tokens.space[3] }}>
          <Button danger data-action="connector-disconnect" onClick={onDisconnect}>
            {t(`${P}.detail.disconnect`)}
          </Button>
        </div>
      )}
    </div>
  )
}

/** 授权弹窗内容（方式 B 设备码 / 扫码，第 23.5.7.3 节）；手机上不显示二维码，只给按钮。 */
export function AuthPromptBody({
  title,
  prompt,
  status,
  message,
  now,
  mobile,
  onRetry,
  onCopy,
}: {
  title: string
  prompt: AuthPrompt
  status: AuthStatus
  message?: string | undefined
  now: number
  mobile: boolean
  onRetry: () => void
  onCopy?: (() => void) | undefined
}) {
  const { t } = useTranslation()
  if (status === 'done') {
    return (
      <div data-zk="connector-auth" data-status="done" style={{ textAlign: 'center', padding: px(tokens.space[4]) }}>
        <CheckCircleFilled style={{ fontSize: 40, color: cssVar('color.success') }} aria-hidden="true" />
        <div
          style={{ fontSize: tokens.font.size.lg, fontWeight: tokens.font.weight.semibold, marginTop: tokens.space[2] }}
        >
          {t(`${P}.auth.done`)}
        </div>
        <div style={muted}>{t(`${P}.auth.doneDesc`, { title })}</div>
      </div>
    )
  }
  if (status !== 'pending') {
    const head =
      status === 'expired'
        ? t(`${P}.auth.expired`)
        : status === 'denied'
          ? t(`${P}.auth.denied`)
          : t(`${P}.auth.failed`)
    return (
      <div
        data-zk="connector-auth"
        data-status={status}
        style={{ display: 'grid', gap: tokens.space[3], justifyItems: 'center' }}
      >
        <CloseCircleFilled
          style={{ fontSize: 36, color: status === 'expired' ? cssVar('color.warning') : cssVar('color.error') }}
          aria-hidden="true"
        />
        <div style={{ fontWeight: tokens.font.weight.semibold }}>{head}</div>
        {message && <div style={muted}>{message}</div>}
        <Button type="primary" data-action="connector-auth-retry" onClick={onRetry}>
          {t(`${P}.auth.retry`)}
        </Button>
      </div>
    )
  }
  const left = authCountdown(prompt.expiresAt, now)
  const url = prompt.url ?? ''
  // 关联应用（link）要在电脑浏览器里操作页面，不给二维码（ADR-493）
  const link = prompt.kind === 'link'
  return (
    <div
      data-zk="connector-auth"
      data-status="pending"
      data-step={prompt.step}
      style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}
    >
      {prompt.step && (
        <div data-zk="connector-auth-step" style={{ fontWeight: tokens.font.weight.semibold }}>
          {t(prompt.step === 'link_app' ? `${P}.auth.stepLinkApp` : `${P}.auth.stepSignIn`, { title })}
        </div>
      )}
      <div style={{ display: 'flex', gap: tokens.space[4], alignItems: 'center', flexWrap: 'wrap' }}>
        {!mobile && !link && (prompt.qrData || url) && (
          <div data-zk="connector-auth-qr" style={{ flex: 'none' }}>
            {prompt.qrData?.startsWith('data:image/') ? (
              <img src={prompt.qrData} alt="" width={148} height={148} />
            ) : (
              <QRCode value={url} size={148} bordered={false} />
            )}
          </div>
        )}
        <ol
          style={{
            margin: 0,
            paddingLeft: tokens.space[5],
            display: 'grid',
            gap: tokens.space[2],
            flex: 1,
            minWidth: 180,
          }}
        >
          {link ? (
            <>
              <li>{t(`${P}.auth.linkApp1`)}</li>
              <li>{t(`${P}.auth.linkApp2`)}</li>
            </>
          ) : mobile ? (
            <li>{t(`${P}.auth.mobileStep`)}</li>
          ) : (
            <>
              <li>{t(`${P}.auth.step1`, { title })}</li>
              <li>{t(`${P}.auth.step2`)}</li>
            </>
          )}
        </ol>
      </div>
      {prompt.userCode && (
        <div style={{ fontSize: tokens.font.size.base }}>{t(`${P}.auth.code`, { code: prompt.userCode })}</div>
      )}
      {url && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
          {!mobile && (
            <Typography.Text
              code
              style={{ overflowWrap: 'anywhere', wordBreak: 'break-all' }}
              data-zk="connector-auth-url"
            >
              {url}
            </Typography.Text>
          )}
          <div style={{ display: 'flex', gap: tokens.space[2], flexWrap: 'wrap' }}>
            {!mobile && (
              <Button icon={<CopyOutlined />} data-action="connector-auth-copy" onClick={onCopy}>
                {t(`${P}.auth.copy`)}
              </Button>
            )}
            <Button
              type={mobile ? 'primary' : 'default'}
              block={mobile}
              icon={<ExportOutlined />}
              data-action="connector-auth-open"
              href={url}
              target="_blank"
              rel="noopener noreferrer"
            >
              {mobile ? t(`${P}.auth.openMobile`) : t(`${P}.auth.open`)}
            </Button>
          </div>
        </div>
      )}
      <div data-zk="connector-auth-waiting" style={muted}>
        {left ? t(`${P}.auth.waiting`, { time: left.text }) : t(`${P}.auth.waitingNoTime`)}
      </div>
    </div>
  )
}

/** 连接器目录的一项（第 23.5.7.5 节各列）；窄屏时自动折行。 */
export function CatalogItemView({
  item,
  onGrant,
  onOptions,
  onCheck,
  check,
  checking,
  busy,
}: {
  item: CatalogItem
  onGrant: () => void
  onOptions: (patch: { enabled?: boolean; allowPersonalAuth?: boolean; allowSessionRule?: boolean }) => void
  onCheck: () => void
  check?: ReachCheck | undefined
  checking?: boolean
  busy?: boolean
}) {
  const { t } = useTranslation()
  const mode = grantMode(item.grants)
  const current = item.versions.find((v) => v.current)?.version ?? item.version
  const cell: CSSProperties = { display: 'grid', gap: tokens.space[1], minWidth: 0, alignContent: 'start' }
  const head: CSSProperties = { ...muted, fontWeight: tokens.font.weight.medium }
  return (
    <CardFrame zk="catalog-item" extra={{ 'data-name': item.name }}>
      <div
        style={{
          display: 'grid',
          gridTemplateColumns: `repeat(auto-fit, minmax(${px(170)}, 1fr))`,
          gap: tokens.space[4],
        }}
      >
        <div style={cell}>
          <span style={head}>{t(`${C}.cols.connector`)}</span>
          <div style={{ display: 'flex', gap: tokens.space[2], alignItems: 'center' }}>
            <ConnectorIcon title={item.title} iconData={item.iconData} size={32} />
            <div style={{ minWidth: 0 }}>
              <Typography.Text strong>{item.title}</Typography.Text>
              <div style={muted}>
                {current} · {item.license}
              </div>
            </div>
          </div>
        </div>
        <div style={cell}>
          <span style={head}>{t(`${C}.cols.status`)}</span>
          <span>
            {item.options.enabled === false ? (
              <StatusTag tone="neutral">{t(`${C}.closed`)}</StatusTag>
            ) : (
              <StatusTag tone="success">{t(`${C}.imported`)}</StatusTag>
            )}
            {item.versions.length > 1 && (
              <span style={muted}> {t(`${C}.versions`, { count: item.versions.length })}</span>
            )}
          </span>
          <Button
            size="small"
            type="link"
            style={{ padding: 0, justifySelf: 'start' }}
            loading={checking}
            data-action="connector-check"
            onClick={onCheck}
          >
            {t(`${C}.check`)}
          </Button>
          {check && (
            <span
              data-zk="catalog-check"
              data-ok={check.ok ? 'true' : 'false'}
              style={{ ...muted, color: check.ok ? cssVar('color.success') : cssVar('color.error') }}
            >
              {check.ok
                ? t(`${C}.checkOk`, { title: item.title })
                : t(`${C}.checkFail`, {
                    domains: check.items
                      .filter((i) => !i.ok)
                      .map((i) => i.domain)
                      .join('、'),
                  })}
            </span>
          )}
        </div>
        {/* 员工各自用官方命令行授权的连接器不需要任何企业应用凭据，不显示这一列（ADR-493） */}
        {item.enterpriseApp && (
          <div style={cell}>
            <span style={head}>{t(`${C}.cols.app`)}</span>
            {item.enterpriseApp ? (
              <span data-zk="catalog-app">
                {/* 飞书 / 钉钉 / 企业微信：用登录方式里的应用凭据；智能机器人、服务号：在企业机器人渠道里填（用户追加 3） */}
                {appCredentialFromLogin(item.enterpriseApp.kind)
                  ? t(`${C}.appFromLogin`, { title: item.enterpriseApp.title })
                  : item.enterpriseApp.title}{' '}
                {item.enterpriseApp.configured ? (
                  <StatusTag tone="success">{t(`${C}.appConfigured`)}</StatusTag>
                ) : (
                  <Link to={appCredentialPath(item.enterpriseApp.kind)} data-action="catalog-app-configure">
                    {t(appCredentialFromLogin(item.enterpriseApp.kind) ? `${C}.appMissing` : `${C}.appMissingBot`)}
                  </Link>
                )}
              </span>
            ) : null}
          </div>
        )}
        <div style={cell}>
          <span style={head}>{t(`${C}.cols.grants`)}</span>
          <span data-zk="catalog-grants" data-mode={mode}>
            {mode === 'all'
              ? t(`${C}.grantAll`)
              : mode === 'none'
                ? t(`${C}.grantNone`)
                : item.grants.map((g) => g.label).join('、')}
          </span>
          <Button size="small" style={{ justifySelf: 'start' }} data-action="connector-grant-edit" onClick={onGrant}>
            {t(`${C}.grantEdit`)}
          </Button>
        </div>
        <div style={cell}>
          <span style={head}>{t(`${C}.cols.options`)}</span>
          <span
            style={{ display: 'flex', gap: tokens.space[2], alignItems: 'center', fontSize: tokens.font.size.base }}
          >
            <Switch
              size="small"
              aria-label={t(`${C}.enabled`)}
              data-action="connector-admin-enabled"
              checked={item.options.enabled !== false}
              disabled={busy}
              onChange={(v) => onOptions({ enabled: v })}
            />
            {item.supportsOrg ? t(`${C}.enabled`) : t(`${C}.enabledPersonal`)}
          </span>
          {item.supportsPersonal && item.supportsOrg && (
            <span
              style={{ display: 'flex', gap: tokens.space[2], alignItems: 'center', fontSize: tokens.font.size.base }}
            >
              <Switch
                size="small"
                aria-label={t(`${C}.allowPersonal`)}
                data-action="connector-allow-personal"
                checked={item.options.allowPersonalAuth}
                disabled={busy}
                onChange={(v) => onOptions({ allowPersonalAuth: v })}
              />
              {t(`${C}.allowPersonal`)}
            </span>
          )}
          <span
            style={{ display: 'flex', gap: tokens.space[2], alignItems: 'center', fontSize: tokens.font.size.base }}
          >
            <Switch
              size="small"
              aria-label={t(`${C}.allowSession`)}
              data-action="connector-allow-session"
              checked={item.options.allowSessionRule}
              disabled={busy}
              onChange={(v) => onOptions({ allowSessionRule: v })}
            />
            {t(`${C}.allowSession`)}
          </span>
        </div>
        <div style={cell}>
          <span style={head}>{t(`${C}.cols.usage`)}</span>
          {/* 三项各自不断行，窄宽下只在项与项之间换行（r7 遗留 4） */}
          <span
            data-zk="catalog-usage"
            style={{ display: 'flex', flexWrap: 'wrap', columnGap: tokens.space[2], fontSize: tokens.font.size.base }}
          >
            {(
              [
                ['connected', item.usage.connected],
                ['calls', item.usage.calls7d],
                ['outbound', item.usage.outbound7d],
              ] as const
            ).map(([k, n], i) => (
              <span key={k} style={{ display: 'contents' }}>
                {i > 0 && (
                  <span aria-hidden="true" style={muted}>
                    ·
                  </span>
                )}
                <span data-zk="catalog-usage-part" style={{ whiteSpace: 'nowrap' }}>
                  {t(`${C}.usageParts.${k}`, { count: n })}
                </span>
              </span>
            ))}
          </span>
        </div>
      </div>
      {item.problems.length > 0 && (
        <Alert
          type="warning"
          showIcon
          title={t(`${C}.problems`)}
          description={
            <ul style={{ margin: 0, paddingLeft: tokens.space[5] }}>
              {item.problems.map((p) => (
                <li key={p}>{p}</li>
              ))}
            </ul>
          }
        />
      )}
    </CardFrame>
  )
}

/** 空目录：说明 + 导入命令（可复制）。 */
export function CatalogEmpty({ command }: { command: string }) {
  const { t } = useTranslation()
  return (
    <EmptyState
      illustration="apps"
      title={t(`${C}.empty`)}
      description={
        <div style={{ display: 'grid', gap: tokens.space[2], justifyItems: 'center' }}>
          <span>{t(`${C}.emptyDesc`)}</span>
          <Typography.Text
            code
            copyable={{ text: command }}
            data-zk="catalog-import-command"
            style={{ overflowWrap: 'anywhere' }}
          >
            {command}
          </Typography.Text>
        </div>
      }
    />
  )
}

/** 公司还没有开通（如钉钉的命令行访问，ADR-404）：员工自己完成不了，给"通知管理员"。 */
export function OrgDisabledPanel({
  title,
  message,
  notice,
  onNotify,
}: {
  title: string
  message?: string | undefined
  /** idle：还没通知；busy：发送中；sent：已通知；before：之前通知过。 */
  notice: 'idle' | 'busy' | 'sent' | 'before'
  onNotify: () => void
}) {
  const { t } = useTranslation()
  return (
    <div
      data-zk="connector-auth"
      data-status="org_disabled"
      style={{ display: 'grid', gap: tokens.space[3], justifyItems: 'center', textAlign: 'center' }}
    >
      <CloseCircleFilled style={{ fontSize: 36, color: cssVar('color.warning') }} aria-hidden="true" />
      <div style={{ fontWeight: tokens.font.weight.semibold }}>{t(`${P}.auth.orgDisabled`, { title })}</div>
      {/* 服务端说明只是重复标题时不再显示；始终给出"你自己完成不了、可以通知管理员" */}
      <div style={muted}>{t(`${P}.auth.orgDisabledDesc`, { title })}</div>
      {message && !message.includes(t(`${P}.auth.orgDisabled`, { title })) && !message.startsWith(`公司${title}`) && (
        <div style={muted}>{message}</div>
      )}
      {notice === 'sent' || notice === 'before' ? (
        <StatusTag tone="success">{t(notice === 'sent' ? `${P}.auth.notified` : `${P}.auth.notifiedBefore`)}</StatusTag>
      ) : (
        <Button type="primary" data-action="connector-notify-admin" loading={notice === 'busy'} onClick={onNotify}>
          {t(`${P}.auth.notifyAdmin`)}
        </Button>
      )}
    </div>
  )
}
