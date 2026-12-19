// /admin/integrations/connectors：连接器目录（第 23.5.7.5 节，ADR-383）。各列：连接器、状态、需要的企业应用、开放给、
// 选项、使用情况；空目录给出导入命令。"允许员工添加自定义连接"总开关从外部服务页移到这里（复用 PersonalMcpAdminCard）。

import { ApartmentOutlined, CloseOutlined, ReloadOutlined, TeamOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { GroupListOutput } from '@zeokeel/api-client'
import { brandIds } from '@zeokeel/brand'
import { useTranslation } from '@zeokeel/i18n'
import { shortId, useApiClient, useDepartmentNames } from '@zeokeel/renderer'
import { cssVar, ErrorState, PageHeader, tokens } from '@zeokeel/ui'
import { Button, Card, Checkbox, Modal, Skeleton, Typography } from 'antd'
import { useState } from 'react'
import { SubjectPicker, type SubjectType } from '../../shared/pickers.tsx'
import { idem, useAction } from '../../shared/useAction.ts'
import { PersonalMcpAdminCard } from '../federation/PersonalMcpAdminCard.tsx'
import { CatalogEmpty, CatalogItemView } from './ConnectorViews.tsx'
import {
  CATALOG_KEY,
  type Catalog,
  type CatalogItem,
  type Grant,
  grantArgs,
  grantMode,
  type ReachCheck,
} from './connectors.ts'

const C = 'integrationsPage.catalog'
const TYPES: readonly SubjectType[] = ['department', 'group']

function GrantModal({ item, onClose, onSaved }: { item: CatalogItem; onClose: () => void; onSaved: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { busy, run, message } = useAction()
  const [all, setAll] = useState(grantMode(item.grants) === 'all')
  const [list, setList] = useState<Grant[]>(item.grants.filter((g) => g.subjectType !== 'all'))
  const [picking, setPicking] = useState<{ subjectType: SubjectType; subjectId?: string | undefined }>({
    subjectType: 'department',
  })
  const deptName = useDepartmentNames()
  const groups = useQuery({
    queryKey: ['platform.group.list', 'names'],
    staleTime: 300_000,
    retry: false,
    queryFn: ({ signal }) => client.call<GroupListOutput>('platform.group.list', { limit: 200 }, { signal }),
  })
  const add = () => {
    const id = picking.subjectId
    if (!id || picking.subjectType === 'user') return
    const label =
      picking.subjectType === 'department'
        ? deptName(id)
        : (groups.data?.items.find((g) => g.id === id)?.name ?? shortId(id))
    const g: Grant = { subjectType: picking.subjectType, subjectId: id, label }
    setList((l) => (l.some((x) => x.subjectType === g.subjectType && x.subjectId === g.subjectId) ? l : [...l, g]))
    setPicking({ subjectType: picking.subjectType })
  }
  const save = () =>
    void run(async () => {
      await client.call('platform.connector.grant.set', grantArgs(item.name, all, list), idem())
      void message.success(t(`${C}.grantSaved`))
      onSaved()
    })
  return (
    <Modal
      okText={t('common.save')}
      open
      title={t(`${C}.grantTitle`, { title: item.title })}
      onCancel={onClose}
      onOk={save}
      okButtonProps={{ loading: busy, 'data-action': 'connector-grant-save' } as never}
      destroyOnHidden
      width={560}
    >
      <div data-zk="connector-grant-modal" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
        <Checkbox checked={all} data-action="connector-grant-all" onChange={(e) => setAll(e.target.checked)}>
          {t(`${C}.grantAllLabel`)}
        </Checkbox>
        {!all && (
          <>
            <div style={{ display: 'flex', gap: tokens.space[2], alignItems: 'center' }}>
              <div style={{ flex: 1, minWidth: 0 }}>
                <SubjectPicker types={TYPES} value={picking} onChange={setPicking} />
              </div>
              <Button data-action="connector-grant-add" disabled={!picking.subjectId} onClick={add}>
                {t(`${C}.grantAdd`)}
              </Button>
            </div>
            {list.length === 0 ? (
              <Typography.Text type="secondary">{t(`${C}.grantEmpty`)}</Typography.Text>
            ) : (
              <ul style={{ listStyle: 'none', margin: 0, padding: 0, display: 'grid', gap: tokens.space[1] }}>
                {list.map((g) => (
                  <li
                    key={`${g.subjectType}:${g.subjectId}`}
                    data-zk="connector-grant-row"
                    style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2] }}
                  >
                    {g.subjectType === 'department' ? <ApartmentOutlined /> : <TeamOutlined />}
                    <span style={{ flex: 1, minWidth: 0 }}>{g.label}</span>
                    <Button
                      size="small"
                      type="text"
                      icon={<CloseOutlined />}
                      aria-label={g.label}
                      onClick={() => setList((l) => l.filter((x) => x !== g))}
                    />
                  </li>
                ))}
              </ul>
            )}
          </>
        )}
      </div>
    </Modal>
  )
}

export function ConnectorCatalogPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const [granting, setGranting] = useState<CatalogItem | undefined>()
  const [checks, setChecks] = useState<Record<string, ReachCheck>>({})
  const [checking, setChecking] = useState<string | undefined>()
  const q = useQuery({
    queryKey: CATALOG_KEY,
    queryFn: ({ signal }) => client.call<Catalog>('platform.connector.catalog', {}, { signal }),
  })
  const refresh = () => qc.invalidateQueries({ queryKey: CATALOG_KEY })
  const items = q.data?.items ?? []
  return (
    <div data-zk="connector-catalog" style={{ display: 'flex', flexDirection: 'column', gap: tokens.layout.cardGap }}>
      <PageHeader
        title={t('integrations.catalog')}
        description={t('integrationsPage.catalogIntro')}
        actions={
          <Button icon={<ReloadOutlined />} data-action="catalog-refresh" onClick={() => void refresh()}>
            {t(`${C}.refresh`)}
          </Button>
        }
      />
      {q.isPending ? (
        <Skeleton active />
      ) : q.error && !q.data ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : items.length === 0 ? (
        <Card>
          <CatalogEmpty
            command={q.data?.importCommand ?? `${brandIds.id} connector import ${brandIds.id}-connectors-<日期>.tar`}
          />
        </Card>
      ) : (
        <div style={{ display: 'grid', gap: tokens.space[3] }}>
          {items.map((it) => (
            <CatalogItemView
              key={it.name}
              item={it}
              busy={busy}
              check={checks[it.name]}
              checking={checking === it.name}
              onGrant={() => setGranting(it)}
              onOptions={(patch) =>
                void run(async () => {
                  await client.call('platform.connector.options.set', { name: it.name, ...patch }, idem())
                  void message.success(t(`${C}.optionsSaved`))
                  await refresh()
                })
              }
              onCheck={() => {
                setChecking(it.name)
                void run(async () => {
                  const r = await client.call<ReachCheck>('platform.connector.check', { name: it.name })
                  setChecks((c) => ({ ...c, [it.name]: r }))
                }).finally(() => setChecking(undefined))
              }}
            />
          ))}
        </div>
      )}
      <section data-zk="catalog-custom" style={{ display: 'grid', gap: tokens.space[2], marginTop: tokens.space[4] }}>
        <h2 style={{ margin: 0, fontSize: tokens.font.size.md }}>{t(`${C}.customTitle`)}</h2>
        <span style={{ color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }}>
          {t(`${C}.customHint`)}
        </span>
        <PersonalMcpAdminCard />
      </section>
      {granting && (
        <GrantModal
          item={granting}
          onClose={() => setGranting(undefined)}
          onSaved={() => {
            setGranting(undefined)
            void refresh()
          }}
        />
      )}
    </div>
  )
}
