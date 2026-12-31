import { useQueryClient } from '@tanstack/react-query'
import type { PlatformUser } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useMe } from '@zeokeel/renderer'
import {
  BUILTIN_BACKGROUNDS,
  effectiveAppearance,
  errorText,
  normalizeAppearance,
  StatusTag,
  usePwa,
} from '@zeokeel/ui'
import { ActionSheet, List, Switch, Toast } from 'antd-mobile'
import { useState } from 'react'
import { useNavigate } from 'react-router'
import { clearUserData } from '../drafts/drafts.ts'
import { PendingEntry } from '../drafts/PendingList.tsx'
import { localStore } from '../drafts/store.ts'
import { ErrorView, Loading, Page } from '../layout/Page.tsx'
import { MeSettingsList } from '../me/pages.tsx'
import { InstallItem } from '../pwa/InstallItem.tsx'
import { PREFERENCES_KEY, usePreferences, useSiteAppearance } from '../theme.tsx'

const THEMES = ['light', 'dark', 'system'] as const
const KNOWN_ROLES = new Set(['platform_admin', 'auditor'])

/**
 * /me（ADR-145）：头像卡片（姓名、账号、主部门与职务、平台角色）→ 待提交（离线新建队列）→ 个人设置
 * （微信不再单独成项，在 "连接器" 里，与桌面一致，ADR-424）
 * （审批委托、通知设置、修改密码，ADR-121）→ 通用（外观、打开桌面版）→ 退出登录（最下方，同时清空本人的离线草稿与队列）。
 */
export function MePage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const me = useMe()
  return (
    <Page title={t('mobile.tab.me')} back={false}>
      {me.error && <ErrorView error={me.error} onRetry={() => void me.refetch()} />}
      {me.isPending && <Loading />}
      {me.data && <ProfileCard user={me.data} />}
      <PendingEntry user={me.data?.id} />
      <MeSettingsList />
      <GeneralList />
      <List className="m-me-logout">
        <List.Item
          data-action="logout"
          arrowIcon={false}
          onClick={async () => {
            if (me.data) await clearUserData(localStore(), me.data.id).catch(() => {})
            await client.auth.logout().catch(() => {})
            qc.clear()
            navigate('/login', { replace: true })
          }}
        >
          {t('app.logout')}
        </List.Item>
      </List>
    </Page>
  )
}

/** 头像卡片：姓名首字头像、姓名、账号；主部门（带职务）在前，其余部门随后；平台角色标签。 */
function ProfileCard({ user }: { user: PlatformUser }) {
  const { t } = useTranslation()
  const depts = [...(user.departments ?? [])].sort((a, b) => Number(b.isPrimary) - Number(a.isPrimary))
  const deptText = depts.map((d) => (d.title ? `${d.name} · ${d.title}` : d.name)).join('、')
  const roles = (user.platformRoles ?? []).filter((r) => KNOWN_ROLES.has(r))
  const initial = [...(user.displayName || user.username).trim()][0]?.toUpperCase() ?? '?'
  return (
    <section className="m-me-profile" data-zk="me-profile">
      <span className="m-me-avatar" data-zk="me-avatar" aria-hidden="true">
        {initial}
      </span>
      <div className="m-me-who">
        <div className="m-me-name">{user.displayName || user.username}</div>
        <div className="m-me-sub">{user.username}</div>
        {deptText && <div className="m-me-sub">{deptText}</div>}
        {roles.length > 0 && (
          <div className="m-me-roles">
            {roles.map((r) => (
              <StatusTag key={r} tone="accent">
                {t(`mobileMe.roles.${r}`)}
              </StatusTag>
            ))}
          </div>
        )}
      </div>
    </section>
  )
}

/**
 * 通用：外观（浅色 / 深色 / 跟随系统，保存到个人偏好 theme，ADR-147）、背景与减少透明度（偏好 appearance，与桌面同一键，
 * ADR-439；"我的图片" 在电脑上上传）与打开桌面版。
 */
function GeneralList() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const prefs = usePreferences()
  const site = normalizeAppearance(useSiteAppearance()) ?? {}
  const [picking, setPicking] = useState(false)
  const [pickingBg, setPickingBg] = useState(false)
  const install = usePwa().install
  const current = THEMES.find((x) => x === prefs.data?.theme) ?? 'light'
  const mine = normalizeAppearance(prefs.data?.appearance) ?? {}
  const eff = effectiveAppearance(prefs.data?.appearance, site)
  const bg = eff.background
  const bgName = (c: string) => t(`mobileMe.backgrounds.${c === 'plain' || c === 'custom' ? c : c.slice(8)}`)
  const bgChoices = [
    'plain',
    ...BUILTIN_BACKGROUNDS.map((b) => `builtin:${b.id}`),
    ...(mine.customVersion ? ['custom'] : []),
  ]
  const setPref = async (key: string, value: unknown) => {
    try {
      await client.call('platform.ui.preferences.set', { key, value })
      qc.setQueryData(PREFERENCES_KEY, { ...(prefs.data ?? {}), [key]: value })
    } catch (e) {
      Toast.show({ icon: 'fail', content: errorText(t, e) })
    }
  }
  const save = (theme: string) => setPref('theme', theme)
  return (
    <>
      <List header={t('mobileMe.general')} data-zk="me-more">
        <List.Item data-action="appearance" extra={t(`mobileMe.themes.${current}`)} onClick={() => setPicking(true)}>
          {t('mobileMe.appearance')}
        </List.Item>
        <List.Item
          extra={
            <Switch
              data-zk="immersive"
              checked={eff.immersive}
              onChange={(v) => void setPref('appearance', { ...mine, immersive: v })}
            />
          }
        >
          {t('mobileMe.immersiveGlass')}
        </List.Item>
        {eff.immersive && (
          <>
            <List.Item
              data-action="background"
              extra={bgName(bg)}
              description={mine.customVersion ? undefined : t('mobileMe.backgroundHint')}
              onClick={() => setPickingBg(true)}
            >
              {t('mobileMe.background')}
            </List.Item>
            <List.Item
              extra={
                <Switch
                  data-zk="reduce-transparency"
                  checked={mine.reduceTransparency === true}
                  onChange={(v) => void setPref('appearance', { ...mine, reduceTransparency: v })}
                />
              }
            >
              {t('mobileMe.reduceTransparency')}
            </List.Item>
          </>
        )}
        {/* 桌面版在站点根路径，不在移动端路由内 */}
        <List.Item onClick={() => window.location.assign('/?desktop=1')}>{t('mobile.openDesktop')}</List.Item>
        {/* 添加到主屏幕（第 12.14 节）：浏览器支持且尚未安装时才有 */}
        <InstallItem mode={install} />
      </List>
      <ActionSheet
        visible={picking}
        onClose={() => setPicking(false)}
        cancelText={t('common.cancel')}
        actions={THEMES.map((x) => ({
          key: x,
          text: t(`mobileMe.themes.${x}`),
          ...(x === current ? { bold: true } : {}),
        }))}
        onAction={(a) => {
          setPicking(false)
          if (a.key !== current) void save(String(a.key))
        }}
      />
      <ActionSheet
        visible={pickingBg}
        onClose={() => setPickingBg(false)}
        cancelText={t('common.cancel')}
        actions={bgChoices.map((x) => ({ key: x, text: bgName(x), ...(x === bg ? { bold: true } : {}) }))}
        onAction={(a) => {
          setPickingBg(false)
          if (a.key !== bg) void setPref('appearance', { ...mine, background: String(a.key) })
        }}
      />
    </>
  )
}
