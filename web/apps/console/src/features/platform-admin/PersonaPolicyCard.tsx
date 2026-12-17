// /admin/assistant「助理人设与组织守则」（第 21.14.1、21.14.4 节，ADR-256、259）：默认名字、默认守则模板、
// 不可覆盖的组织守则；记忆只显示数量统计。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  ADMIN_PERSONA_KEY,
  type AdminPersona,
  AGENT_GUIDELINES_MAX,
  AGENT_NAME_MAX,
  getAdminPersona,
  setAdminPersona,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, ErrorState, errorText, formatCount, tokens } from '@zeokeel/ui'
import { App, Button, Card, Input, Skeleton } from 'antd'
import { type CSSProperties, useEffect, useState } from 'react'
import { idem } from '../../shared/useAction.ts'

const field: CSSProperties = { display: 'flex', flexDirection: 'column', gap: tokens.space[1] }
const hint: CSSProperties = { fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }

export function PersonaPolicyCard() {
  const { t } = useTranslation()
  const client = useApiClient()
  const q = useQuery({ queryKey: ADMIN_PERSONA_KEY, queryFn: ({ signal }) => getAdminPersona(client, { signal }) })
  return (
    <Card data-zk="persona-policy" title={t('personaPolicy.title')}>
      <p style={{ marginTop: 0, color: cssVar('color.textSecondary') }}>{t('personaPolicy.desc')}</p>
      {q.isPending ? (
        <Skeleton active />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} size="compact" />
      ) : (
        <PersonaForm data={q.data} />
      )}
    </Card>
  )
}

function PersonaForm({ data }: { data: AdminPersona }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { message } = App.useApp()
  const [name, setName] = useState(data.defaultName)
  const [guide, setGuide] = useState(data.defaultGuidelines)
  const [org, setOrg] = useState(data.orgGuidelines)
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    setName(data.defaultName)
    setGuide(data.defaultGuidelines)
    setOrg(data.orgGuidelines)
  }, [data])
  const dirty = name !== data.defaultName || guide !== data.defaultGuidelines || org !== data.orgGuidelines
  const save = async () => {
    setBusy(true)
    try {
      const next = await setAdminPersona(
        client,
        {
          ...(name !== data.defaultName ? { defaultName: name } : {}),
          ...(guide !== data.defaultGuidelines ? { defaultGuidelines: guide } : {}),
          ...(org !== data.orgGuidelines ? { orgGuidelines: org } : {}),
        },
        idem(),
      )
      qc.setQueryData(ADMIN_PERSONA_KEY, next)
      void message.success(t('personaPolicy.saved'))
    } catch (e) {
      void message.error(errorText(t, e))
    } finally {
      setBusy(false)
    }
  }
  const s = data.stats
  const stat = (label: string, v: number, zk: string) => (
    <div data-zk={zk} style={{ minWidth: 120 }}>
      <div style={hint}>{label}</div>
      <div style={{ fontSize: tokens.font.size.xl, fontWeight: tokens.font.weight.semibold }}>{formatCount(v)}</div>
    </div>
  )
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4] }}>
      <div style={field}>
        <span id="persona-default-name-label">{t('personaPolicy.defaultName')}</span>
        <Input
          data-zk="persona-default-name"
          aria-labelledby="persona-default-name-label"
          value={name}
          maxLength={AGENT_NAME_MAX}
          placeholder={t('personaPolicy.defaultNamePlaceholder')}
          onChange={(e) => setName(e.target.value)}
          style={{ maxWidth: 320 }}
        />
      </div>
      <div style={field}>
        <span id="persona-default-guidelines-label">{t('personaPolicy.defaultGuidelines')}</span>
        <span style={hint}>{t('personaPolicy.defaultGuidelinesHint')}</span>
        <Input.TextArea
          data-zk="persona-default-guidelines"
          aria-labelledby="persona-default-guidelines-label"
          value={guide}
          maxLength={AGENT_GUIDELINES_MAX}
          showCount
          autoSize={{ minRows: 3, maxRows: 10 }}
          onChange={(e) => setGuide(e.target.value)}
        />
      </div>
      <div style={field}>
        <span id="persona-org-guidelines-label">{t('personaPolicy.orgGuidelines')}</span>
        <span style={hint}>{t('personaPolicy.orgGuidelinesHint')}</span>
        <Input.TextArea
          data-zk="persona-org-guidelines"
          aria-labelledby="persona-org-guidelines-label"
          value={org}
          maxLength={AGENT_GUIDELINES_MAX}
          showCount
          autoSize={{ minRows: 3, maxRows: 10 }}
          onChange={(e) => setOrg(e.target.value)}
        />
      </div>
      <div>
        <Button
          type="primary"
          data-action="persona-policy-save"
          disabled={!dirty}
          loading={busy}
          onClick={() => void save()}
        >
          {t('personaPolicy.save')}
        </Button>
      </div>
      <div data-zk="persona-memory-stats" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
        <span style={{ fontWeight: tokens.font.weight.medium }}>{t('personaPolicy.stats')}</span>
        <span style={hint}>{t('personaPolicy.statsHint')}</span>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[6] }}>
          {stat(t('personaPolicy.statEmployees'), s.employees, 'persona-stat-employees')}
          {stat(t('personaPolicy.statLongTerm'), s.longTerm, 'persona-stat-longterm')}
          {stat(t('personaPolicy.statDaily'), s.daily, 'persona-stat-daily')}
          {stat(t('personaPolicy.statDisabled'), s.disabled, 'persona-stat-disabled')}
        </div>
      </div>
    </div>
  )
}
