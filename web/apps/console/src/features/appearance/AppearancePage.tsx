import { CheckOutlined, PlusOutlined } from '@ant-design/icons'
import { useQueryClient } from '@tanstack/react-query'
import type { UiBackgroundImage, UiPreferences } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import {
  type Appearance,
  type BackdropImage,
  type BackgroundChoice,
  BLUR_MAX,
  BUILTIN_BACKGROUNDS,
  backdropModel,
  DIM_MAX,
  detectGlass,
  type EffectiveAppearance,
  effectiveAppearance,
  glassVars,
  lowEndDevice,
  normalizeAppearance,
  PageHeader,
  Section,
  themeTokens,
  useColorScheme,
  useMediaQuery,
} from '@zeokeel/ui'
import { Button, Segmented, Slider, Space, Switch, Typography } from 'antd'
import { type CSSProperties, type ReactNode, useRef, useState } from 'react'
import { useSiteAppearance } from '../../shared/appearance.ts'
import { PREFERENCES_KEY, SITE_APPEARANCE_KEY, usePreferences } from '../../shared/preferences.ts'
import { useAction } from '../../shared/useAction.ts'
import { useCapabilities } from '../useNav.ts'

import { backgroundImageKey, useBackgroundImage } from './imageCache.ts'
import { checkImageFile, prepareImage } from './prepareImage.ts'
import './appearance.css'

const THEMES = ['light', 'dark', 'system'] as const
const SITE_CAP = 'platform.ui.appearance.default.set'

/** 选项卡片的缩略图：背景 + 玻璃侧栏 + 内容层（与真实外壳同一套计算）。 */
function Thumb({ choice, image, a }: { choice: BackgroundChoice; image?: BackdropImage | undefined; a: Appearance }) {
  const t = themeTokens(useColorScheme())
  const model = backdropModel({ ...a, background: choice, source: 'me' }, t, image)
  const glass = a.immersive && !a.reduceTransparency
  const style = (model && glass ? { ...glassVars(model.levels) } : {}) as CSSProperties
  return (
    <span
      className="zk-ap-thumb"
      style={style}
      data-image={glass ? 'true' : 'false'}
      data-ambient={glass && !model ? 'true' : 'false'}
    >
      {model && (
        <span
          className="zk-ap-thumb-img"
          style={{ backgroundImage: model.url, ...(model.blur ? { filter: `blur(${model.blur / 4}px)` } : {}) }}
        />
      )}
      {model && model.dim > 0 && <span className="zk-ap-thumb-dim" style={{ opacity: model.dim / 100 }} />}
      <span className="zk-ap-thumb-side" />
      <span className="zk-ap-thumb-sheet">
        <span className="zk-ap-thumb-line" />
        <span className="zk-ap-thumb-line zk-ap-thumb-line-short" />
      </span>
    </span>
  )
}

function Tile({
  checked,
  label,
  tag,
  onSelect,
  children,
  action,
}: {
  checked: boolean
  label: string
  tag?: string | undefined
  onSelect: () => void
  children: ReactNode
  action: string
}) {
  return (
    // biome-ignore lint/a11y/useSemanticElements: 带缩略图的卡片式单选，role=radio 足够表达
    <button
      type="button"
      role="radio"
      aria-checked={checked}
      className="zk-ap-tile"
      data-action={action}
      onClick={onSelect}
    >
      {children}
      <span className="zk-ap-tile-label">
        {label}
        {tag && <span className="zk-ap-tile-tag">{tag}</span>}
        {checked && <CheckOutlined className="zk-ap-tile-check" />}
      </span>
    </button>
  )
}

/** 大预览：当前选择下的外壳（玻璃侧栏、内容层、一块实底卡片、一个浮动菜单）。 */
function Preview({ a, image, solid }: { a: EffectiveAppearance; image?: BackdropImage | undefined; solid: boolean }) {
  const { t } = useTranslation()
  const tk = themeTokens(useColorScheme())
  const model = backdropModel(a, tk, image)
  const style = (model && !solid ? glassVars(model.levels) : {}) as CSSProperties
  return (
    <div
      className="zk-ap-preview"
      style={style}
      data-image={solid ? 'false' : 'true'}
      data-ambient={!solid && !model ? 'true' : 'false'}
      data-zk="appearance-preview"
    >
      {model && (
        <div
          className="zk-ap-thumb-img"
          style={{ backgroundImage: model.url, ...(model.blur ? { filter: `blur(${model.blur / 2}px)` } : {}) }}
        />
      )}
      {model && model.dim > 0 && <div className="zk-ap-thumb-dim" style={{ opacity: model.dim / 100 }} />}
      <div className="zk-ap-preview-side">
        <span className="zk-ap-preview-pill" />
        <span className="zk-ap-preview-item" data-active="true" />
        <span className="zk-ap-preview-item" />
        <span className="zk-ap-preview-item" />
      </div>
      <div className="zk-ap-preview-sheet">
        <div className="zk-ap-preview-title">{t('appearancePage.previewTitle')}</div>
        <div className="zk-ap-preview-sub">{t('appearancePage.previewLine')}</div>
        <div className="zk-ap-preview-card">
          <span className="zk-ap-thumb-line" />
          <span className="zk-ap-thumb-line zk-ap-thumb-line-short" />
        </div>
        <div className="zk-ap-preview-menu">
          <span>{t('appearancePage.previewMenu')}</span>
          <span className="zk-ap-thumb-line" />
          <span className="zk-ap-thumb-line zk-ap-thumb-line-short" />
        </div>
      </div>
    </div>
  )
}

/** 背景选择（本人或全站共用）。 */
function BackgroundGrid({
  value,
  a,
  customImage,
  siteChoice,
  onPick,
  onUpload,
  prefix,
}: {
  value: BackgroundChoice
  a: Appearance
  customImage?: BackdropImage | undefined
  siteChoice?: BackgroundChoice | undefined
  onPick: (c: BackgroundChoice) => void
  onUpload: () => void
  prefix: string
}) {
  const { t } = useTranslation()
  const tag = (c: BackgroundChoice) => (siteChoice === c ? t('appearancePage.siteDefaultTag') : undefined)
  return (
    <div className="zk-ap-grid" role="radiogroup" aria-label={t('appearancePage.background')}>
      <Tile
        checked={value === 'plain'}
        label={t('appearancePage.plain')}
        tag={tag('plain')}
        onSelect={() => onPick('plain')}
        action={`${prefix}-plain`}
      >
        <Thumb choice="plain" a={a} />
      </Tile>
      {BUILTIN_BACKGROUNDS.map((b) => {
        const c = `builtin:${b.id}` as const
        return (
          <Tile
            key={b.id}
            checked={value === c}
            label={t(`appearancePage.builtin.${b.id}`)}
            tag={tag(c)}
            onSelect={() => onPick(c)}
            action={`${prefix}-${b.id}`}
          >
            <Thumb choice={c} a={a} />
          </Tile>
        )
      })}
      <Tile
        checked={value === 'custom'}
        label={t('appearancePage.custom')}
        tag={tag('custom')}
        onSelect={() => (customImage ? onPick('custom') : onUpload())}
        action={`${prefix}-custom`}
      >
        {customImage ? (
          <Thumb choice="custom" a={a} image={customImage} />
        ) : (
          <span className="zk-ap-thumb zk-ap-thumb-add">
            <PlusOutlined />
          </span>
        )}
      </Tile>
    </div>
  )
}

/** 隐藏的文件选择框：选中后在浏览器内缩小转 JPEG，再交给服务端校验、缩放保存（ADR-437）。 */
function useImagePicker(scope: 'me' | 'site', onDone: (out: UiBackgroundImage) => Promise<void>) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const ref = useRef<HTMLInputElement>(null)
  const { busy, run, message } = useAction()
  const input = (
    <input
      ref={ref}
      type="file"
      accept="image/*"
      hidden
      data-zk={`appearance-file-${scope}`}
      onChange={(e) => {
        const file = e.target.files?.[0]
        e.target.value = ''
        if (!file) return
        const bad = checkImageFile(file)
        if (bad) {
          void message.error(t(`appearancePage.error.${bad}`))
          return
        }
        void run(async () => {
          let dataUri: string
          try {
            dataUri = await prepareImage(file)
          } catch {
            throw new Error(t('appearancePage.error.read'))
          }
          const out = await client.call<UiBackgroundImage>('platform.ui.background.set', { scope, dataUri })
          qc.removeQueries({ queryKey: backgroundImageKey(scope) })
          await onDone(out)
        })
      }}
    />
  )
  return { input, open: () => ref.current?.click(), busy }
}

/** /me/appearance：主题、界面效果（默认实底 / 可选沉浸玻璃）、背景（纯色 / 内置 / 我的图片）、模糊与淡化、减少透明度；管理员另有全站默认背景。 */
export function AppearancePage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { run } = useAction()
  const scheme = useColorScheme()
  const prefs = usePreferences().data ?? {}
  const site = useSiteAppearance()
  const caps = useCapabilities()
  const systemReduce = useMediaQuery('(prefers-reduced-transparency: reduce)', false)
  const mine = normalizeAppearance(prefs.appearance) ?? {}
  const eff = effectiveAppearance(prefs.appearance, site)
  // 本人的取值（模糊、淡化在拖动时先只改预览，松手后保存）
  const [draft, setDraft] = useState<{ blur: number; dim: number } | null>(null)
  const current: EffectiveAppearance = { ...eff, ...(draft ?? {}) }
  const myImage = useBackgroundImage(mine.customVersion ? 'me' : undefined, mine.customVersion)
  const siteNorm = normalizeAppearance(site) ?? {}
  const siteImage = useBackgroundImage(siteNorm.customVersion ? 'site' : undefined, siteNorm.customVersion)
  const shownImage = eff.background === 'custom' ? (eff.source === 'site' ? siteImage : myImage) : undefined
  const theme = THEMES.find((x) => x === prefs.theme) ?? 'light'

  const setPref = (key: string, value: unknown) =>
    run(async () => {
      qc.setQueryData<UiPreferences>(PREFERENCES_KEY, (old) => ({ ...(old ?? {}), [key]: value }))
      try {
        await client.call('platform.ui.preferences.set', { key, value })
      } catch (e) {
        void qc.invalidateQueries({ queryKey: PREFERENCES_KEY })
        throw e
      }
    })
  const saveAppearance = (patch: Partial<Appearance>) => {
    return setPref('appearance', { ...mine, ...patch })
  }
  const me = useImagePicker('me', async (out) => {
    if (!out.version) return
    await saveAppearance({ background: 'custom', customVersion: out.version, blur: current.blur, dim: current.dim })
  })
  const removeMine = () =>
    void run(async () => {
      await client.call('platform.ui.background.set', { scope: 'me', dataUri: null })
      qc.removeQueries({ queryKey: backgroundImageKey('me') })
      const { customVersion: _drop, ...rest } = mine
      const next = { ...rest, ...(eff.background === 'custom' && eff.source === 'me' ? { background: 'plain' } : {}) }
      qc.setQueryData<UiPreferences>(PREFERENCES_KEY, (old) => ({ ...(old ?? {}), appearance: next }))
      await client.call('platform.ui.preferences.set', { key: 'appearance', value: next })
    })

  // 设备 / 浏览器 / 系统是否能呈现沉浸玻璃；不能时无论开关如何都回退实底
  const glassAuto = typeof window !== 'undefined' && !detectGlass(true, false)
  const lowEnd = typeof navigator !== 'undefined' && lowEndDevice(navigator as never)
  const customActive = eff.background === 'custom' && eff.source === 'me'
  const opaque = (() => {
    if (!customActive || !shownImage) return false
    const m = backdropModel(current, themeTokens(scheme), shownImage)
    return !!m && (m.levels.sheet >= 92 || m.levels.shell >= 92)
  })()

  return (
    <div className="zk-ap" data-page="me-appearance">
      <PageHeader title={t('appearance.nav')} description={t('appearancePage.hint')} />
      <div className="zk-ap-layout">
        <div className="zk-ap-main">
          <Section title={t('appearancePage.theme')}>
            <Segmented
              data-zk="appearance-theme"
              value={theme}
              options={THEMES.map((x) => ({ value: x, label: t(`appearancePage.themes.${x}`) }))}
              onChange={(v) => void setPref('theme', v)}
            />
          </Section>
          <Section title={t('appearancePage.effect')}>
            <div className="zk-ap-switch">
              <div>
                <div>{t('appearancePage.immersive')}</div>
                <Typography.Text type="secondary">{t('appearancePage.immersiveHint')}</Typography.Text>
              </div>
              <Switch
                data-zk="appearance-immersive"
                checked={eff.immersive}
                onChange={(v) => void saveAppearance({ immersive: v })}
                aria-label={t('appearancePage.immersive')}
              />
            </div>
            {glassAuto && eff.immersive && !eff.reduceTransparency && (
              <Typography.Paragraph type="secondary" className="zk-ap-note">
                {systemReduce ? t('appearancePage.systemReduce') : lowEnd ? t('appearancePage.lowEnd') : null}
              </Typography.Paragraph>
            )}
          </Section>
          {eff.immersive && (
            <Section title={t('appearancePage.background')}>
              <Typography.Paragraph type="secondary">{t('appearancePage.backgroundHint')}</Typography.Paragraph>
              <BackgroundGrid
                value={eff.background}
                a={current}
                customImage={myImage}
                siteChoice={siteNorm.background}
                onPick={(c) => void saveAppearance({ background: c })}
                onUpload={me.open}
                prefix="appearance-bg"
              />
              {me.input}
              <div className="zk-ap-custom" data-zk="appearance-custom">
                <Space wrap>
                  <Button onClick={me.open} loading={me.busy} data-action="appearance-upload">
                    {me.busy
                      ? t('appearancePage.uploading')
                      : myImage
                        ? t('appearancePage.replace')
                        : t('appearancePage.upload')}
                  </Button>
                  {myImage && (
                    <Button type="text" danger onClick={removeMine} data-action="appearance-remove">
                      {t('appearancePage.remove')}
                    </Button>
                  )}
                </Space>
                <Typography.Text type="secondary" className="zk-ap-note">
                  {t('appearancePage.uploadHint')}
                </Typography.Text>
                {customActive && (
                  <div className="zk-ap-sliders">
                    <div className="zk-ap-slider" data-zk="appearance-blur">
                      <span>{t('appearancePage.blur')}</span>
                      <Slider
                        aria-label={t('appearancePage.blur')}
                        min={0}
                        max={BLUR_MAX}
                        value={current.blur}
                        onChange={(v) => setDraft({ blur: v, dim: current.dim })}
                        onChangeComplete={(v) =>
                          void saveAppearance({ blur: v, dim: current.dim }).then(() => setDraft(null))
                        }
                      />
                    </div>
                    <div className="zk-ap-slider" data-zk="appearance-dim">
                      <span>{t('appearancePage.dim')}</span>
                      <Slider
                        aria-label={t('appearancePage.dim')}
                        min={0}
                        max={DIM_MAX}
                        value={current.dim}
                        onChange={(v) => setDraft({ blur: current.blur, dim: v })}
                        onChangeComplete={(v) =>
                          void saveAppearance({ blur: current.blur, dim: v }).then(() => setDraft(null))
                        }
                      />
                    </div>
                    <Typography.Text type="secondary" className="zk-ap-note">
                      {opaque ? t('appearancePage.autoContrast') : t('appearancePage.dimHint')}
                    </Typography.Text>
                  </div>
                )}
              </div>
            </Section>
          )}
          {eff.immersive && (
            <Section title={t('appearancePage.transparency')}>
              <div className="zk-ap-switch">
                <div>
                  <div>{t('appearancePage.reduce')}</div>
                  <Typography.Text type="secondary">{t('appearancePage.reduceHint')}</Typography.Text>
                </div>
                <Switch
                  data-zk="appearance-reduce"
                  checked={eff.reduceTransparency || systemReduce}
                  disabled={systemReduce}
                  onChange={(v) => void saveAppearance({ reduceTransparency: v })}
                  aria-label={t('appearancePage.reduce')}
                />
              </div>
              {glassAuto && !eff.reduceTransparency && (
                <Typography.Paragraph type="secondary" className="zk-ap-note">
                  {systemReduce ? t('appearancePage.systemReduce') : lowEnd ? t('appearancePage.lowEnd') : null}
                </Typography.Paragraph>
              )}
            </Section>
          )}
          {caps?.has(SITE_CAP) && <SiteDefault site={siteNorm} siteImage={siteImage} />}
        </div>
        <aside className="zk-ap-aside" aria-label={t('appearancePage.preview')}>
          <Preview
            a={current}
            image={shownImage}
            solid={!current.immersive || current.reduceTransparency || glassAuto}
          />
        </aside>
      </div>
    </div>
  )
}

/** 全站默认背景（管理员，ADR-438）：没选过背景的成员看到它。 */
function SiteDefault({ site, siteImage }: { site: Partial<Appearance>; siteImage?: BackdropImage | undefined }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { run, message } = useAction()
  const [pick, setPick] = useState<BackgroundChoice>(site.background ?? 'plain')
  const base: Appearance = {
    background: pick,
    blur: site.blur ?? 24,
    dim: site.dim ?? 20,
    reduceTransparency: false,
    immersive: true,
  }
  const save = (appearance: { background: BackgroundChoice; blur: number; dim: number } | null, version?: string) =>
    run(async () => {
      await client.call('platform.ui.appearance.default.set', { appearance })
      qc.setQueryData(
        SITE_APPEARANCE_KEY,
        appearance
          ? { ...appearance, ...(appearance.background === 'custom' ? { customVersion: version } : {}) }
          : null,
      )
      void message.success(t('appearancePage.siteSaved'))
    })
  const picker = useImagePicker('site', async (out) => {
    if (!out.version) return
    setPick('custom')
    await save({ background: 'custom', blur: base.blur, dim: base.dim }, out.version)
  })
  const name = (c: BackgroundChoice | undefined) =>
    !c || c === 'plain'
      ? t('appearancePage.plain')
      : c === 'custom'
        ? t('appearancePage.custom')
        : t(`appearancePage.builtin.${c.slice(8)}`)
  return (
    <Section title={t('appearancePage.site')} id="appearance-site">
      <div data-zk="appearance-site">
        <Typography.Paragraph type="secondary">{t('appearancePage.siteHint')}</Typography.Paragraph>
        <Typography.Paragraph>
          {site.background
            ? t('appearancePage.siteCurrent', { name: name(site.background) })
            : t('appearancePage.siteNone')}
        </Typography.Paragraph>
        <BackgroundGrid
          value={pick}
          a={base}
          customImage={siteImage}
          onPick={setPick}
          onUpload={picker.open}
          prefix="appearance-site"
        />
        {picker.input}
        <Space wrap className="zk-ap-site-actions">
          <Button
            type="primary"
            data-action="appearance-site-apply"
            disabled={pick === (site.background ?? 'plain')}
            onClick={() =>
              void save(
                { background: pick, blur: base.blur, dim: base.dim },
                pick === 'custom' ? site.customVersion : undefined,
              )
            }
          >
            {t('appearancePage.siteApply')}
          </Button>
          <Button onClick={picker.open} loading={picker.busy} data-action="appearance-site-upload">
            {t('appearancePage.siteUpload')}
          </Button>
          {site.background && site.background !== 'plain' && (
            <Button
              type="text"
              data-action="appearance-site-clear"
              onClick={() => {
                setPick('plain')
                void save(null)
              }}
            >
              {t('appearancePage.siteClear')}
            </Button>
          )}
        </Space>
      </div>
    </Section>
  )
}
