// /studio/:app/settings/appearance：应用外观（branding），左侧表单、右侧站点实时预览；保存写草稿（第 12.12、5.4 节）。

import { DeleteOutlined, UploadOutlined } from '@ant-design/icons'
import { ApiError } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { manifestFromDsl } from '@zeokeel/renderer'
import { AppIcon, cssVar, ErrorState, hairline, PageHeader, px, Section, tokens, ZkBrandScope } from '@zeokeel/ui'
import { Alert, Button, ColorPicker, Form, Input, Segmented, Select, Skeleton, Space, Typography, Upload } from 'antd'
import { useEffect, useMemo, useState } from 'react'
import { useParams } from 'react-router'
import { useAction } from '../../shared/useAction.ts'
import { useDraft, useSaveDraft } from './api.ts'
import {
  applyBranding,
  type BrandingValue,
  brandingErrors,
  brandingOf,
  LOGO_TYPES,
  LogoError,
  lowContrast,
  readLogo,
} from './branding.ts'

const DEFAULT_PRIMARY = tokens.color.primary

interface NavLabel {
  key: string
  label: string
}

/** 站点外观的实时预览：顶栏（Logo / 图标块 + 标题）、导航（左侧或顶部）、主色按钮、密度与页脚。 */
export function BrandingPreview({
  branding: b,
  fallbackTitle,
  icon,
  nav,
}: {
  branding: BrandingValue
  fallbackTitle: string
  icon?: string | undefined
  nav: readonly NavLabel[]
}) {
  const { t } = useTranslation()
  const title = b.title || fallbackTitle
  const primary = b.primaryColor || DEFAULT_PRIMARY
  const compact = b.density === 'compact'
  const top = b.navLayout === 'top'
  const items = nav.length > 0 ? nav : [{ key: '_', label: t('builder.appearance.sampleNav') }]
  const navItem = (n: NavLabel, i: number) => (
    <div
      key={n.key}
      style={{
        padding: `${px(compact ? 4 : 8)} ${px(12)}`,
        borderRadius: tokens.radius.control,
        whiteSpace: 'nowrap',
        color: i === 0 ? cssVar('color.primary') : cssVar('color.text'),
        background: i === 0 ? cssVar('color.primaryBgSubtle') : undefined,
      }}
    >
      {n.label}
    </div>
  )
  return (
    <ZkBrandScope branding={{ primaryColor: primary }} density={compact ? 'compact' : 'default'}>
      <div
        data-zk="branding-preview"
        data-nav={top ? 'top' : 'sidebar'}
        style={{ border: hairline(cssVar('color.border')), borderRadius: tokens.radius.card, overflow: 'hidden' }}
      >
        <div
          style={{
            display: 'flex',
            alignItems: 'center',
            gap: tokens.space[3],
            padding: `0 ${px(16)}`,
            height: compact ? 44 : 52,
            borderBottom: hairline(cssVar('color.split')),
            background: cssVar('color.bgContainer'),
          }}
        >
          <AppIcon name={title} icon={icon ?? null} logo={b.logo || null} color={primary} size={28} />
          <span className="zk-ellipsis" style={{ fontWeight: tokens.font.weight.semibold }} data-zk="preview-title">
            {title}
          </span>
          {top && (
            <div style={{ display: 'flex', gap: tokens.space[1], marginLeft: tokens.space[4] }}>
              {items.slice(0, 7).map(navItem)}
            </div>
          )}
        </div>
        <div style={{ display: 'flex', minHeight: 220, background: cssVar('color.bgLayout') }}>
          {!top && (
            <div
              style={{
                width: 160,
                padding: tokens.space[2],
                background: cssVar('color.bgSider'),
                borderRight: hairline(cssVar('color.split')),
              }}
            >
              {items.map(navItem)}
            </div>
          )}
          <div
            style={{ flex: 1, padding: tokens.space[4], display: 'grid', gap: tokens.space[3], alignContent: 'start' }}
          >
            <Space>
              <Button type="primary">{t('builder.appearance.sampleAction')}</Button>
              <Button>{t('builder.appearance.sampleSecondary')}</Button>
            </Space>
            <div style={{ display: 'grid', gap: compact ? 2 : 6 }}>
              {[1, 2, 3].map((i) => (
                <div
                  key={i}
                  style={{
                    height: compact ? 28 : 36,
                    background: cssVar('color.bgContainer'),
                    border: hairline(cssVar('color.split')),
                    borderRadius: tokens.radius.control,
                  }}
                />
              ))}
            </div>
          </div>
        </div>
        {b.footer && (
          <div
            data-zk="preview-footer"
            style={{
              padding: `${px(8)} ${px(16)}`,
              fontSize: tokens.font.size.xs,
              color: cssVar('color.textTertiary'),
              borderTop: hairline(cssVar('color.split')),
            }}
          >
            {b.footer}
          </div>
        )}
      </div>
    </ZkBrandScope>
  )
}

export function AppearancePage() {
  const { t } = useTranslation()
  const { app = '' } = useParams()
  const draft = useDraft(app)
  const { save } = useSaveDraft(app)
  const { busy, run, message } = useAction()
  const source = draft.data?.version.source ?? ''
  const [b, setB] = useState<BrandingValue>()
  const [logoError, setLogoError] = useState<string>()
  useEffect(() => {
    if (draft.data && b === undefined) setB(brandingOf(draft.data.version.source ?? ''))
  }, [draft.data, b])
  const manifest = useMemo(() => manifestFromDsl(app, draft.data?.version.content), [app, draft.data])
  if (draft.error) return <ErrorState error={draft.error} onRetry={() => void draft.refetch()} />
  if (!draft.data || b === undefined) return <Skeleton active />

  const errors = brandingErrors(b)
  const set = (k: keyof BrandingValue, v: string | undefined) => setB({ ...b, [k]: v })
  const err = (k: keyof BrandingValue) =>
    errors[k] ? { validateStatus: 'error' as const, help: t(`builder.appearance.error.${errors[k]}`) } : {}
  const views = Object.entries(manifest.views ?? {})
  const nav: NavLabel[] = ((manifest.navigation?.items ?? []) as Array<Record<string, unknown>>).map((it, i) => {
    const obj = typeof it.object === 'string' ? manifest.objects[it.object]?.title : undefined
    const view = typeof it.view === 'string' ? manifest.views?.[it.view]?.title : undefined
    return { key: String(i), label: String(it.title ?? obj ?? view ?? it.object ?? it.view ?? '') }
  })
  const appTitle = manifest.app?.title ?? app
  const submit = () =>
    run(async () => {
      try {
        await save({ source: applyBranding(source, b), ifContentHash: draft.data?.version.contentHash })
      } catch (e) {
        if (e instanceof ApiError && e.code === 'conflict') throw new Error(t('builder.changes.conflict'))
        throw e
      }
      void message.success(t('builder.appearance.saved'))
    })

  return (
    <div data-page="studio-appearance">
      <PageHeader
        title={t('builder.appearance.title')}
        description={t('builder.appearance.hint')}
        actions={
          <Button
            type="primary"
            loading={busy}
            disabled={Object.keys(errors).length > 0}
            onClick={() => void submit()}
            data-action="save"
          >
            {t('builder.appearance.save')}
          </Button>
        }
      />
      <div
        style={{
          display: 'grid',
          gap: tokens.layout.cardGap,
          gridTemplateColumns: `minmax(${px(320)}, 2fr) minmax(0, 3fr)`,
          alignItems: 'start',
        }}
      >
        <Section title={t('builder.appearance.settings')}>
          <Form layout="vertical" requiredMark={false}>
            <Form.Item label={t('builder.appearance.siteTitle')} {...err('title')}>
              <Input
                value={b.title ?? ''}
                placeholder={appTitle}
                maxLength={60}
                onChange={(e) => set('title', e.target.value === '' ? undefined : e.target.value)}
              />
            </Form.Item>
            <Form.Item
              label={t('builder.appearance.logo')}
              extra={t('builder.appearance.logoHint')}
              {...(logoError ? { validateStatus: 'error', help: logoError } : err('logo'))}
            >
              <Space>
                {b.logo && (
                  <img
                    src={b.logo}
                    alt={t('builder.appearance.logo')}
                    style={{ width: 40, height: 40, objectFit: 'contain' }}
                  />
                )}
                <Upload
                  accept={LOGO_TYPES.join(',')}
                  showUploadList={false}
                  beforeUpload={(file) => {
                    setLogoError(undefined)
                    readLogo(file).then(
                      (uri) => set('logo', uri),
                      (e: unknown) =>
                        setLogoError(t(`builder.appearance.logoError.${e instanceof LogoError ? e.problem : 'type'}`)),
                    )
                    return false
                  }}
                >
                  <Button icon={<UploadOutlined />} data-action="upload-logo">
                    {t('builder.appearance.uploadLogo')}
                  </Button>
                </Upload>
                {b.logo && (
                  <Button
                    icon={<DeleteOutlined />}
                    onClick={() => set('logo', undefined)}
                    aria-label={t('builder.appearance.removeLogo')}
                  />
                )}
              </Space>
            </Form.Item>
            <Form.Item label={t('builder.appearance.primaryColor')} {...err('primaryColor')}>
              <Space>
                <ColorPicker
                  value={b.primaryColor || DEFAULT_PRIMARY}
                  disabledAlpha
                  onChange={(c) => set('primaryColor', c.toHexString().toUpperCase())}
                />
                <Input
                  style={{ width: tokens.control.width.sm, fontFamily: tokens.font.familyMono }}
                  value={b.primaryColor ?? ''}
                  placeholder={DEFAULT_PRIMARY}
                  onChange={(e) => set('primaryColor', e.target.value === '' ? undefined : e.target.value)}
                />
              </Space>
            </Form.Item>
            {lowContrast(b.primaryColor) && (
              <Alert
                type="warning"
                showIcon
                title={t('builder.appearance.lowContrast')}
                style={{ marginBottom: tokens.space[4] }}
              />
            )}
            <Form.Item label={t('builder.appearance.navLayout')}>
              <Segmented
                value={b.navLayout ?? 'sidebar'}
                onChange={(v) => set('navLayout', String(v))}
                options={[
                  { value: 'sidebar', label: t('builder.appearance.sidebar') },
                  { value: 'top', label: t('builder.appearance.top') },
                ]}
              />
            </Form.Item>
            <Form.Item label={t('builder.appearance.home')} {...err('home')}>
              <Select
                value={b.home ?? 'auto'}
                onChange={(v) => set('home', v)}
                options={[
                  { value: 'auto', label: t('builder.appearance.homeAuto') },
                  { value: 'todo', label: t('builder.appearance.homeTodo') },
                  ...views.map(([name, v]) => ({ value: name, label: v.title ?? name })),
                ]}
              />
            </Form.Item>
            <Form.Item label={t('builder.appearance.density')}>
              <Segmented
                value={b.density ?? 'comfortable'}
                onChange={(v) => set('density', String(v))}
                options={[
                  { value: 'comfortable', label: t('builder.appearance.comfortable') },
                  { value: 'compact', label: t('builder.appearance.compact') },
                ]}
              />
            </Form.Item>
            <Form.Item label={t('builder.appearance.footer')} {...err('footer')}>
              <Input.TextArea
                value={b.footer ?? ''}
                autoSize={{ minRows: 2, maxRows: 4 }}
                onChange={(e) => set('footer', e.target.value === '' ? undefined : e.target.value)}
              />
            </Form.Item>
          </Form>
        </Section>
        <Section title={t('builder.appearance.preview')}>
          <Typography.Paragraph type="secondary">{t('builder.appearance.previewHint')}</Typography.Paragraph>
          <BrandingPreview branding={b} fallbackTitle={appTitle} icon={manifest.app?.icon} nav={nav} />
        </Section>
      </div>
    </div>
  )
}
