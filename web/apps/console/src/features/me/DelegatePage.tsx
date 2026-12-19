import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  type ApprovalDelegate,
  type DelegateApplyOutput,
  type DelegateListOutput,
  type DelegateSetOutput,
  delegateState,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useMe, useUserNames } from '@zeokeel/renderer'
import { EmptyState, ErrorState, PageHeader, RowActions, StatusTag, tokens, useDateTimeFormat } from '@zeokeel/ui'
import { Alert, Button, Card, DatePicker, Form, Input, List, Radio, Select, Space, Typography } from 'antd'
import { useApps } from '../../shared/apps.ts'
import { UserSearchSelect } from '../../shared/pickers.tsx'
import { idem, useAction } from '../../shared/useAction.ts'
import { type DelegateForm, delegateInput, delegateProblem, overlapsDelegation, sortDelegates } from './delegate.ts'

const KEY = ['platform.delegate.list', 'me']
/** 委托列表缓存键：本人用 KEY；管理员查看他人时按 userId 区分。 */
const delegateListKey = (userId: string | undefined) =>
  userId ? (['platform.delegate.list', 'of', userId] as const) : KEY

const STATE_TONE = { active: 'success', upcoming: 'processing', ended: 'neutral' } as const

/** 我的委托列表：受托人、期间、适用应用、原因与状态；未结束的可撤销，生效中的可把现有待办转给受托人。 */
export function DelegateList({
  items,
  nameOf,
  appName,
  busy,
  loading,
  now = new Date(),
  onRevoke,
  onApply,
}: {
  items: ApprovalDelegate[]
  nameOf: (id: string | null | undefined) => string
  appName: (key: string) => string
  busy?: boolean
  loading?: boolean
  now?: Date
  onRevoke: (d: ApprovalDelegate) => void
  onApply: (d: ApprovalDelegate) => void
}) {
  const { t } = useTranslation()
  const df = useDateTimeFormat()
  return (
    <List
      loading={loading}
      dataSource={sortDelegates(items, now)}
      locale={{
        emptyText: (
          <EmptyState
            size="compact"
            illustration="inbox"
            title={t('delegate.empty')}
            description={t('delegate.emptyHint')}
          />
        ),
      }}
      renderItem={(d) => {
        const state = delegateState(d, now)
        const name = nameOf(d.delegateId)
        return (
          <List.Item
            key={d.id}
            actions={
              state === 'ended'
                ? []
                : [
                    <RowActions
                      key="ops"
                      actions={[
                        {
                          key: 'apply',
                          label: t('delegate.apply'),
                          action: 'delegate-apply',
                          hidden: state !== 'active',
                          disabled: !!busy,
                          confirm: { title: t('delegate.applyConfirm', { name }) },
                          onClick: () => onApply(d),
                        },
                        {
                          key: 'revoke',
                          label: t('delegate.revoke'),
                          action: 'delegate-revoke',
                          danger: true,
                          disabled: !!busy,
                          confirm: { title: t('delegate.revokeConfirm') },
                          onClick: () => onRevoke(d),
                        },
                      ]}
                    />,
                  ]
            }
          >
            <Space orientation="vertical" size={2}>
              <Space wrap>
                <Typography.Text strong>{t('delegate.to', { name })}</Typography.Text>
                <StatusTag tone={STATE_TONE[state]}>{t(`delegate.state.${state}`)}</StatusTag>
              </Space>
              <Typography.Text type="secondary">
                {t('delegate.range2', { from: df.dateTime(d.startsAt), to: df.dateTime(d.endsAt) })}
                {' · '}
                {d.apps?.length ? d.apps.map(appName).join('、') : t('delegate.appsAll')}
              </Typography.Text>
              {d.reason && <Typography.Text type="secondary">{d.reason}</Typography.Text>}
            </Space>
          </List.Item>
        )
      }}
    />
  )
}

/** /me/delegate：审批委托（platform.delegate.list / set / revoke / apply；ADR-075）。 */
export function DelegatePage() {
  const { t } = useTranslation()
  return (
    <div>
      <PageHeader title={t('delegate.title')} description={t('delegate.intro')} />
      <DelegateManager />
    </div>
  )
}

/**
 * 审批委托的新建表单与列表。userId 为空时是本人的委托；否则为平台管理员替该员工设置（如员工请假前来不及设置），
 * 能力相同，只是带 userId（platform.delegate.*，第 9.8 节）。
 */
export function DelegateManager({ userId, userName }: { userId?: string; userName?: string } = {}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const me = useMe()
  const owner = userId ?? me.data?.id
  const forOther = !!userId
  const listKey = delegateListKey(forOther ? userId : undefined)
  const [form] = Form.useForm<DelegateForm>()
  const values = Form.useWatch([], form) as DelegateForm | undefined
  const list = useQuery({
    queryKey: listKey,
    queryFn: ({ signal }) =>
      client.call<DelegateListOutput>('platform.delegate.list', forOther ? { userId } : {}, { signal }),
  })
  const apps = useApps()
  const items = list.data?.items ?? []
  const nameOf = useUserNames([...items.map((d) => d.delegateId), values?.delegateId])
  const appNames = new Map((apps.data ?? []).map((a) => [a.key, a.name || a.key]))
  // 委托不传递：受托人在同一期间也委托了别人时提示（查不到他人的委托时不提示）
  const target = values?.delegateId
  const theirs = useQuery({
    queryKey: ['platform.delegate.list', target],
    enabled: !!target && target !== me.data?.id,
    retry: false,
    queryFn: ({ signal }) => client.call<DelegateListOutput>('platform.delegate.list', { userId: target }, { signal }),
  })
  const input = values ? delegateInput(values) : undefined
  const chained =
    !!input?.startsAt && !!input.endsAt && overlapsDelegation(theirs.data?.items ?? [], input.startsAt, input.endsAt)

  const refresh = () => qc.invalidateQueries({ queryKey: listKey })
  const save = async () => {
    const v = await form.validateFields()
    void run(async () => {
      const out = await client.call<DelegateSetOutput>('platform.delegate.set', { ...delegateInput(v, userId) }, idem())
      // 后端提示（如受托人在该期间也有委托：委托不传递）
      if (out?.warning) void message.warning(out.warning)
      else void message.success(t('delegate.saved'))
      form.resetFields()
      await refresh()
    })
  }
  return (
    <Space orientation="vertical" size="large" style={{ width: '100%' }} data-zk="delegate-manager">
      <Card title={forOther ? t('delegate.createFor', { name: userName ?? '' }) : t('delegate.create')}>
        <Form form={form} layout="vertical" initialValues={{ appMode: 'all' }} style={{ maxWidth: 560 }}>
          <Form.Item
            name="delegateId"
            label={t('delegate.delegate')}
            rules={[
              { required: true },
              {
                validator: (_r, v) =>
                  v && v === owner
                    ? Promise.reject(new Error(forOther ? t('delegate.selfOther') : t('delegate.self')))
                    : Promise.resolve(),
              },
            ]}
          >
            <UserSearchSelect placeholder={t('delegate.delegatePlaceholder')} />
          </Form.Item>
          <Form.Item
            name="range"
            label={t('delegate.period')}
            rules={[
              { required: true },
              {
                validator: (_r, v: DelegateForm['range']) =>
                  delegateProblem({ appMode: 'all', range: v }, undefined) === 'range'
                    ? Promise.reject(new Error(t('delegate.range')))
                    : Promise.resolve(),
              },
            ]}
          >
            <DatePicker.RangePicker showTime aria-label={t('delegate.period')} style={{ width: '100%' }} />
          </Form.Item>
          <Form.Item name="appMode" label={t('delegate.apps')}>
            <Radio.Group
              options={[
                { value: 'all', label: t('delegate.allApps') },
                { value: 'some', label: t('delegate.someApps') },
              ]}
            />
          </Form.Item>
          {values?.appMode === 'some' && (
            <Form.Item name="apps" rules={[{ required: true, type: 'array', min: 1 }]}>
              <Select
                mode="multiple"
                aria-label={t('delegate.pickApps')}
                placeholder={t('delegate.pickApps')}
                loading={apps.isPending}
                options={(apps.data ?? []).map((a) => ({ value: a.key, label: a.name || a.key }))}
              />
            </Form.Item>
          )}
          <Form.Item name="reason" label={t('delegate.reason')} rules={[{ max: 200 }]}>
            <Input placeholder={t('delegate.reasonPlaceholder')} />
          </Form.Item>
          {chained && (
            <Alert
              type="warning"
              showIcon
              style={{ marginBottom: tokens.space[4] }}
              title={t('delegate.chainWarning', { name: nameOf(target) })}
              data-zk="delegate-chain-warning"
            />
          )}
          <Typography.Paragraph type="secondary">{t('delegate.notTransitive')}</Typography.Paragraph>
          <Button type="primary" loading={busy} onClick={() => void save()} data-action="delegate-save">
            {t('delegate.save')}
          </Button>
        </Form>
      </Card>
      <Card title={forOther ? t('delegate.listOf', { name: userName ?? '' }) : t('delegate.list')}>
        {/* 出错且没有已加载的数据时只显示错误与重试，不显示空状态（ADR-130） */}
        {list.error && list.data === undefined ? (
          <ErrorState error={list.error} onRetry={() => void list.refetch()} />
        ) : (
          <DelegateList
            items={items}
            nameOf={nameOf}
            appName={(k) => appNames.get(k) ?? k}
            busy={busy}
            loading={list.isPending}
            onRevoke={(d) =>
              void run(async () => {
                await client.call('platform.delegate.revoke', { id: d.id }, idem())
                void message.success(t('delegate.revoked'))
                await refresh()
              })
            }
            onApply={(d) =>
              void run(async () => {
                const out = await client.call<DelegateApplyOutput>('platform.delegate.apply', { id: d.id }, idem())
                void message.success(t('delegate.applied', { count: out?.moved ?? 0 }))
                // 不能转交的待办（如受托人就是发起人）逐条提示
                if (out?.skipped?.length)
                  void message.warning(
                    t('delegate.skipped', { count: out.skipped.length, list: out.skipped.join('；') }),
                  )
              })
            }
          />
        )}
      </Card>
    </Space>
  )
}
