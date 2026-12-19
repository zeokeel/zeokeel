// 助理设置抽屉（第 21.14.1 节，ADR-256）：名字、头像、工作守则（组织守则只读）、记忆开关与「助理记得什么」入口。
// 入口：AI 工作台左侧栏底部的助理身份行（RailTools.tsx，ADR-287）。

import { UploadOutlined } from '@ant-design/icons'
import { useQueryClient } from '@tanstack/react-query'
import {
  AGENT_GUIDELINES_MAX,
  AGENT_NAME_MAX,
  AGENT_PROFILE_KEY,
  type AgentProfile,
  updateAgentProfile,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, errorText, hairline, px, tokens } from '@zeokeel/ui'
import { App, Button, Drawer, Input, Switch, Typography } from 'antd'
import { type CSSProperties, type ReactNode, useEffect, useRef, useState } from 'react'
import { Link } from 'react-router'
import { WECHAT_CARD_PATH } from '../../shared/connectorPaths.ts'
import { idem } from '../../shared/useAction.ts'
import { AgentAvatar, AVATAR_PRESET_KEYS, useAgentProfile } from './AgentAvatar.tsx'
import { avatarFileError, draftOf, MEMORY_PAGE_PATH, type PersonaDraft, profilePatch, resizeAvatar } from './persona.ts'

const section: CSSProperties = { display: 'flex', flexDirection: 'column', gap: tokens.space[2] }
const label: CSSProperties = { fontWeight: tokens.font.weight.medium, color: cssVar('color.text') }
const hint: CSSProperties = { fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }

function Section({
  title,
  extra,
  children,
  zk,
}: {
  title: string
  extra?: ReactNode
  children: ReactNode
  zk: string
}) {
  return (
    <section data-zk={zk} style={section}>
      <div style={{ display: 'flex', alignItems: 'baseline', justifyContent: 'space-between', gap: tokens.space[2] }}>
        <span style={label}>{title}</span>
        {extra}
      </div>
      {children}
    </section>
  )
}

export function AssistantSettingsDrawer({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { t } = useTranslation()
  const profile = useAgentProfile()
  return (
    <Drawer
      open={open}
      onClose={onClose}
      title={t('assistantPersona.title')}
      size={460}
      destroyOnHidden
      rootClassName="zk-assistant-settings"
      styles={{ body: { display: 'flex', flexDirection: 'column', gap: tokens.space[5] } }}
    >
      {profile.data ? (
        <SettingsForm profile={profile.data} onClose={onClose} />
      ) : profile.isError ? (
        <div data-zk="assistant-settings-error" style={section}>
          <Typography.Text type="danger">{t('assistantPersona.loadFailed')}</Typography.Text>
          <div>
            <Button onClick={() => void profile.refetch()}>{t('assistantPersona.retry')}</Button>
          </div>
        </div>
      ) : null}
    </Drawer>
  )
}

function SettingsForm({ profile, onClose }: { profile: AgentProfile; onClose: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { message } = App.useApp()
  const [draft, setDraft] = useState<PersonaDraft>(() => draftOf(profile))
  const [busy, setBusy] = useState(false)
  const fileRef = useRef<HTMLInputElement>(null)
  useEffect(() => setDraft(draftOf(profile)), [profile])
  const patch = profilePatch(profile, draft)
  const dirty = Object.keys(patch).length > 0

  const save = async (input = patch) => {
    setBusy(true)
    try {
      const next = await updateAgentProfile(client, input, idem())
      qc.setQueryData(AGENT_PROFILE_KEY, next)
      void message.success(t('assistantPersona.saved'))
      return true
    } catch (e) {
      void message.error(errorText(t, e))
      return false
    } finally {
      setBusy(false)
    }
  }

  const pick = async (file: File | undefined) => {
    if (!file) return
    const err = avatarFileError(file)
    if (err) {
      void message.error(t(err === 'invalid' ? 'assistantPersona.uploadInvalid' : 'assistantPersona.uploadTooLarge'))
      return
    }
    try {
      setDraft((d) => ({ ...d, avatar: '' }))
      const url = await resizeAvatar(file)
      setDraft((d) => ({ ...d, avatar: url }))
    } catch {
      void message.error(t('assistantPersona.uploadInvalid'))
    }
  }

  const presetButton = (value: string, key: string, title: string) => {
    const selected = draft.avatar === value
    return (
      <button
        key={key}
        type="button"
        data-action="assistant-avatar-pick"
        data-avatar={key}
        aria-pressed={selected}
        aria-label={title}
        title={title}
        onClick={() => setDraft((d) => ({ ...d, avatar: value }))}
        style={{
          padding: tokens.space[1],
          borderRadius: '50%',
          border: hairline(selected ? cssVar('color.primary') : 'transparent'),
          background: 'none',
          cursor: 'pointer',
          lineHeight: 0,
        }}
      >
        <AgentAvatar avatar={value} size={36} />
      </button>
    )
  }
  const uploaded = draft.avatar.startsWith('data:image/') ? draft.avatar : undefined

  return (
    <>
      <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[3] }}>
        <AgentAvatar avatar={draft.avatar} size={56} />
        <div style={{ display: 'flex', flexDirection: 'column', minWidth: 0 }}>
          <span style={{ fontSize: tokens.font.size.lg, fontWeight: tokens.font.weight.semibold }}>
            {draft.name.trim() || profile.defaults.name || profile.effectiveName}
          </span>
          <span style={hint}>{t('assistantPersona.privacy')}</span>
        </div>
      </div>

      <Section title={t('assistantPersona.name')} zk="assistant-settings-name">
        <Input
          data-zk="assistant-name-input"
          value={draft.name}
          maxLength={AGENT_NAME_MAX}
          placeholder={t('assistantPersona.namePlaceholder', { name: profile.defaults.name || profile.effectiveName })}
          onChange={(e) => setDraft((d) => ({ ...d, name: e.target.value }))}
        />
      </Section>

      <Section title={t('assistantPersona.avatar')} zk="assistant-settings-avatar">
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[1], alignItems: 'center' }}>
          {presetButton('', 'default', t('assistantPersona.avatarDefault'))}
          {AVATAR_PRESET_KEYS.filter((k) => k !== 'compass').map((k) =>
            presetButton(`preset:${k}`, k, t(`assistantPersona.preset.${k}`)),
          )}
          {uploaded && presetButton(uploaded, 'image', t('assistantPersona.upload'))}
        </div>
        <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], flexWrap: 'wrap' }}>
          <Button
            size="small"
            icon={<UploadOutlined />}
            data-action="assistant-avatar-upload"
            onClick={() => fileRef.current?.click()}
          >
            {t('assistantPersona.upload')}
          </Button>
          <span style={hint}>{t('assistantPersona.uploadHint')}</span>
          <input
            ref={fileRef}
            type="file"
            accept="image/png,image/jpeg,image/webp"
            hidden
            data-zk="assistant-avatar-file"
            onChange={(e) => {
              void pick(e.target.files?.[0])
              e.target.value = ''
            }}
          />
        </div>
      </Section>

      {profile.orgGuidelines.trim() !== '' && (
        <Section title={t('assistantPersona.org')} zk="assistant-settings-org">
          <span style={hint}>{t('assistantPersona.orgHint')}</span>
          <div
            data-zk="assistant-org-guidelines"
            style={{
              whiteSpace: 'pre-wrap',
              padding: `${px(tokens.space[2])} ${px(tokens.space[3])}`,
              borderRadius: tokens.radius.control,
              background: cssVar('color.fillHover'),
              color: cssVar('color.text'),
            }}
          >
            {profile.orgGuidelines}
          </div>
        </Section>
      )}

      <Section
        title={t('assistantPersona.guidelines')}
        zk="assistant-settings-guidelines"
        extra={
          profile.guidelinesSet && profile.defaults.guidelines.trim() !== '' ? (
            <Button
              type="link"
              size="small"
              data-action="assistant-guidelines-reset"
              disabled={busy}
              onClick={() => void save({ resetGuidelines: true })}
            >
              {t('assistantPersona.resetDefault')}
            </Button>
          ) : undefined
        }
      >
        <span style={hint}>{t('assistantPersona.guidelinesHint')}</span>
        <Input.TextArea
          data-zk="assistant-guidelines-input"
          value={draft.guidelines}
          maxLength={AGENT_GUIDELINES_MAX}
          showCount
          autoSize={{ minRows: 5, maxRows: 12 }}
          placeholder={t('assistantPersona.guidelinesPlaceholder')}
          onChange={(e) => setDraft((d) => ({ ...d, guidelines: e.target.value }))}
        />
        {!profile.guidelinesSet && profile.defaults.guidelines.trim() !== '' && (
          <span style={hint} data-zk="assistant-guidelines-default">
            {t('assistantPersona.usingDefault')}
          </span>
        )}
      </Section>

      <Section title={t('assistantPersona.memory')} zk="assistant-settings-memory">
        <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2] }}>
          <Switch
            data-action="assistant-memory-toggle"
            aria-labelledby="assistant-memory-on-label"
            checked={draft.memoryEnabled}
            onChange={(v) => setDraft((d) => ({ ...d, memoryEnabled: v }))}
          />
          <span id="assistant-memory-on-label">{t('assistantPersona.memoryOn')}</span>
        </div>
        <span style={hint}>
          {draft.memoryEnabled
            ? t('assistantPersona.memoryCount', profile.memory)
            : t('assistantPersona.memoryOffHint')}
        </span>
        <div>
          <Link to={MEMORY_PAGE_PATH} onClick={onClose} data-action="assistant-memory-open">
            {t('assistantPersona.memoryOpen')}
          </Link>
        </div>
      </Section>

      {/* 微信绑定已迁到 "连接器" 页的微信卡片（第 23.5.7.1 节，ADR-386），这里只留入口，避免两处 */}
      <Section title={t('states.wechat.label')} zk="assistant-settings-wechat-link">
        <span style={hint}>{t('connectorsPage.settingsWechat')}</span>
        <div>
          <Link to={WECHAT_CARD_PATH} onClick={onClose} data-action="assistant-wechat-open">
            {t('connectorsPage.settingsWechatOpen')}
          </Link>
        </div>
      </Section>

      <div
        style={{
          marginTop: 'auto',
          paddingTop: tokens.space[3],
          borderTop: hairline(cssVar('color.split')),
          display: 'flex',
          justifyContent: 'flex-end',
          gap: tokens.space[2],
        }}
      >
        <Button onClick={onClose}>{t('assistantPersona.cancel')}</Button>
        <Button
          type="primary"
          data-action="assistant-settings-save"
          disabled={!dirty}
          loading={busy}
          onClick={() => void save().then((ok) => ok && onClose())}
        >
          {t('assistantPersona.save')}
        </Button>
      </div>
    </>
  )
}
