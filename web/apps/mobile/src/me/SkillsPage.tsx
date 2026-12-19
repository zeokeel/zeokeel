// /me/skills：手机端 "我的技能"（第 21.3.9 节，ADR-336）：查看本人能用的技能（个人 + 团队，标明来源）、
// 启用 / 停用（团队技能只为自己停用）、删除个人技能。新建与编辑在电脑上（少打字、少配置）。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  connectorSkillSummary,
  deleteMySkill,
  listMySkills,
  MY_SKILLS_KEY,
  type MySkillItem,
  type MySkillList,
  setMySkillStatus,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, errorText, StatusTag, tokens, useDateTimeFormat } from '@zeokeel/ui'
import { Button, Dialog, List, Switch, Toast } from 'antd-mobile'
import { useState } from 'react'
import { Link } from 'react-router'
import { idem } from '../client.ts'
import { ErrorView, Loading, Page } from '../layout/Page.tsx'
import { type Mine, MOBILE_CONNECTORS_KEY } from './ConnectorsPage.tsx'

const TONE = { enabled: 'success', trial: 'warning', disabled: 'neutral' } as const

export function MobileSkillsPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const f = useDateTimeFormat()
  const [busy, setBusy] = useState<string | undefined>()
  const q = useQuery({ queryKey: MY_SKILLS_KEY, queryFn: ({ signal }) => listMySkills(client, { signal }) })
  const run = async (id: string, fn: () => Promise<unknown>, ok: string) => {
    setBusy(id)
    try {
      await fn()
      Toast.show({ icon: 'success', content: ok })
    } catch (e) {
      Toast.show({ content: errorText(t, e) })
    } finally {
      setBusy(undefined)
      await qc.invalidateQueries({ queryKey: MY_SKILLS_KEY })
    }
  }
  const toggle = (s: MySkillItem, on: boolean) => {
    qc.setQueryData<MySkillList>(MY_SKILLS_KEY, (old) =>
      old
        ? { ...old, items: old.items.map((x) => (x.id === s.id ? { ...x, status: on ? 'enabled' : 'disabled' } : x)) }
        : old,
    )
    void run(
      s.id,
      () => setMySkillStatus(client, s.id, on ? 'enabled' : 'disabled', idem()),
      t(on ? 'mobileMe.skillOn' : 'mobileMe.skillOff'),
    )
  }
  const remove = async (s: MySkillItem) => {
    if (!(await Dialog.confirm({ content: t('mobileMe.skillDeleteConfirm', { title: s.title }) }))) return
    await run(s.id, () => deleteMySkill(client, s.id, idem()), t('mobileMe.skillDeleted'))
  }
  const items = q.data?.items ?? []
  // 随连接器提供的技能（只读，ADR-419）：开放给本人的连接器才列出
  const conn = useQuery({
    queryKey: MOBILE_CONNECTORS_KEY,
    queryFn: ({ signal }) => client.call<Mine>('platform.connector.mine', {}, { signal }),
  })
  const groups = (conn.data?.items ?? []).filter((c) => c.status !== 'not_enabled' && (c.skills?.length ?? 0) > 0)
  return (
    <Page title={t('mobileMe.skills')}>
      <div data-zk="m-skills">
        <div className="m-pad" style={{ color: 'var(--adm-color-weak)' }}>
          {t('mobileMe.skillsIntro')}
        </div>
        {q.error && !q.data ? (
          <ErrorView error={q.error} onRetry={() => void q.refetch()} />
        ) : q.isPending ? (
          <Loading />
        ) : items.length === 0 ? (
          <EmptyState illustration="inbox" size="compact" title={t('mobileMe.skillsEmpty')} />
        ) : (
          <List>
            {items.map((s) => (
              <List.Item
                key={s.id}
                data-zk="m-skill-row"
                data-source={s.source}
                description={
                  <span style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}>
                    <span style={{ overflowWrap: 'anywhere' }}>{s.description || s.when}</span>
                    <span
                      style={{ display: 'inline-flex', gap: tokens.space[2], flexWrap: 'wrap', alignItems: 'center' }}
                    >
                      <StatusTag tone={s.source === 'mine' ? 'accent' : 'neutral'}>
                        {t(`mobileMe.skillSource.${s.source}`)}
                      </StatusTag>
                      <StatusTag tone={TONE[s.status]}>{t(`mobileMe.skillStatus.${s.status}`)}</StatusTag>
                      <span>
                        {s.lastSuccessAt
                          ? t('mobileMe.skillLastSuccess', { time: f.relative(s.lastSuccessAt) })
                          : t('mobileMe.skillNeverUsed')}
                      </span>
                    </span>
                    {s.stale && s.status !== 'disabled' && (
                      <span style={{ color: 'var(--adm-color-warning)' }}>{t('mobileMe.skillStale')}</span>
                    )}
                  </span>
                }
                extra={
                  <span style={{ display: 'inline-flex', gap: tokens.space[1], alignItems: 'center' }}>
                    <Switch
                      checked={s.status !== 'disabled'}
                      loading={busy === s.id}
                      data-action="m-skill-toggle"
                      onChange={(v) => toggle(s, v)}
                    />
                    {s.source === 'mine' && (
                      <Button
                        size="mini"
                        fill="none"
                        color="danger"
                        data-action="m-skill-delete"
                        disabled={busy === s.id}
                        onClick={() => void remove(s)}
                      >
                        {t('mobileMe.skillDelete')}
                      </Button>
                    )}
                  </span>
                }
              >
                {s.title}
              </List.Item>
            ))}
          </List>
        )}
        {groups.map((c) => (
          <List
            key={c.name}
            header={t('mobileMe.connectorSkillsFrom', { title: c.title })}
            data-zk="m-connector-skills"
            data-connector={c.name}
          >
            {!c.skillsActive && (
              <List.Item data-zk="m-connector-skill-hint">
                <span style={{ color: 'var(--adm-color-weak)' }}>{c.skillsHint}</span>{' '}
                <Link to="/me/connectors">{t('mobileMe.connectorSkillsAuthorize')}</Link>
              </List.Item>
            )}
            {(c.skills ?? []).map((s) => (
              <List.Item
                key={s.key}
                data-zk="m-connector-skill"
                description={connectorSkillSummary(s.description, s.title) || undefined}
                extra={
                  <StatusTag tone={c.skillsActive ? 'success' : 'neutral'}>
                    {t(c.skillsActive ? 'mobileMe.connectorSkillsActive' : 'mobileMe.connectorSkillsInactive')}
                  </StatusTag>
                }
              >
                {s.title}
              </List.Item>
            ))}
          </List>
        ))}
      </div>
    </Page>
  )
}
