import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { CalendarDay, CalendarGetOutput, CalendarInfo, CalendarListOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { ConfirmButton, cssVar, errorText, hairline, px, ring, tint, tokens } from '@zeokeel/ui'
import {
  Alert,
  Button,
  Card,
  Checkbox,
  Descriptions,
  Flex,
  Form,
  Input,
  InputNumber,
  Modal,
  Radio,
  Select,
  Space,
  Table,
  Tag,
  Tooltip,
  Typography,
} from 'antd'
import { useState } from 'react'
import { idem, useAction } from '../../shared/useAction.ts'
import { AdminPage } from './AdminPage.tsx'
import { type DayKindView, formatHours, monthCells, parseHours } from './calendars.ts'
import './calendars.css'

const LIST_KEY = ['platform.calendar.list']
const WEEKDAYS = [1, 2, 3, 4, 5, 6, 7]
const KIND_STYLE: Record<DayKindView, { background: string; color: string }> = {
  workday: { background: cssVar('color.bgContainer'), color: cssVar('color.text') },
  rest: { background: cssVar('color.fillHover'), color: cssVar('color.textTertiary') },
  holiday: { background: cssVar('status.red.bg'), color: cssVar('status.red.fg') },
  adjusted: { background: cssVar('status.blue.bg'), color: cssVar('status.blue.fg') },
}
// 描边：放假 / 调休上班用各自的前景色（浅色、暗色下底色都偏淡，靠描边辨认），工作日 / 休息日用普通边框
const KIND_BORDER: Record<DayKindView, string> = {
  workday: cssVar('color.border'),
  rest: cssVar('color.border'),
  holiday: cssVar('status.red.fg'),
  adjusted: cssVar('status.blue.fg'),
}

/** 日历摘要：工作日、时间、时区与特殊日期数。 */
export function CalendarSummary({ cal }: { cal: CalendarInfo }) {
  const { t } = useTranslation()
  return (
    <Descriptions size="small" column={{ xs: 1, sm: 2 }}>
      <Descriptions.Item label={t('workCalendar.weekdays')}>
        {cal.weekdays.map((d) => t(`workCalendar.wd.d${d}`)).join('、')}
      </Descriptions.Item>
      <Descriptions.Item label={t('workCalendar.hours')}>{formatHours(cal.hours)}</Descriptions.Item>
      <Descriptions.Item label={t('workCalendar.timezone')}>
        {cal.timezone || t('workCalendar.timezoneServer')}
      </Descriptions.Item>
      <Descriptions.Item label={t('workCalendar.days')}>
        {t('workCalendar.dayCount', { count: cal.dayCount })}
      </Descriptions.Item>
    </Descriptions>
  )
}

/** 年视图：12 个月历，放假与调休上班用颜色区分；点击某天设置。 */
export function YearView({
  year,
  weekdays,
  days,
  onPick,
}: {
  year: number
  weekdays: readonly number[]
  days: readonly CalendarDay[]
  onPick: (date: string) => void
}) {
  const { t } = useTranslation()
  return (
    <div>
      <Space size="middle" wrap style={{ marginBottom: tokens.space[3] }}>
        {(['workday', 'rest', 'holiday', 'adjusted'] as const).map((k) => (
          <Space key={k} size={4}>
            <span
              data-legend={k}
              style={{
                display: 'inline-block',
                width: 16,
                height: 16,
                boxSizing: 'border-box',
                borderRadius: tokens.radius.tag,
                ...KIND_STYLE[k],
                border: hairline(KIND_BORDER[k]),
              }}
            />
            <Typography.Text type="secondary">{t(`workCalendar.legend.${k}`)}</Typography.Text>
          </Space>
        ))}
      </Space>
      <div className="zk-calendars-months">
        {Array.from({ length: 12 }, (_, i) => i + 1).map((month) => (
          <div key={month} data-month={month}>
            <Typography.Text strong>{t('workCalendar.month', { month })}</Typography.Text>
            <div
              style={{
                display: 'grid',
                gridTemplateColumns: 'repeat(7, 1fr)',
                gap: tokens.space[1] / 2,
                marginTop: tokens.space[1],
                fontSize: tokens.font.size.xs,
              }}
            >
              {WEEKDAYS.map((d) => (
                <div key={d} style={{ textAlign: 'center', color: cssVar('color.textTertiary') }}>
                  {t(`workCalendar.wd.d${d}`)}
                </div>
              ))}
              {monthCells(year, month, weekdays, days).map((c, i) =>
                c ? (
                  <Tooltip
                    key={c.date}
                    title={
                      c.note ??
                      (c.kind === 'adjusted' || c.kind === 'holiday' ? t(`workCalendar.legend.${c.kind}`) : undefined)
                    }
                  >
                    <button
                      type="button"
                      data-date={c.date}
                      data-kind={c.kind}
                      aria-label={`${c.date} ${t(`workCalendar.legend.${c.kind}`)}${c.note ? ` ${c.note}` : ''}`}
                      onClick={() => onPick(c.date)}
                      style={{
                        ...KIND_STYLE[c.kind],
                        border: 'none',
                        // 放假 / 调休上班的格子加一圈同色描边，和图例对应
                        boxShadow:
                          c.kind === 'holiday' || c.kind === 'adjusted'
                            ? ring(tint(KIND_BORDER[c.kind], 55))
                            : undefined,
                        borderRadius: tokens.radius.tag,
                        padding: `${px(tokens.space[1] / 2)} 0`,
                        cursor: 'pointer',
                        font: 'inherit',
                        fontWeight:
                          c.kind === 'holiday' || c.kind === 'adjusted'
                            ? tokens.font.weight.semibold
                            : tokens.font.weight.regular,
                      }}
                    >
                      {c.day}
                    </button>
                  </Tooltip>
                ) : (
                  // biome-ignore lint/suspicious/noArrayIndexKey: 月初的空白格没有其他标识
                  <span key={`blank-${i}`} />
                ),
              )}
            </div>
          </div>
        ))}
      </div>
    </div>
  )
}

interface SettingsForm {
  name: string
  title: string
  timezone?: string
  weekdays: number[]
  hours: string
}

/** /admin/calendars：工作日历（platform.calendar.*，ADR-090）。 */
export function CalendarsPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const list = useQuery({
    queryKey: LIST_KEY,
    queryFn: () => client.call<CalendarListOutput>('platform.calendar.list'),
  })
  const [selected, setSelected] = useState<string>('default')
  const [year, setYear] = useState(() => new Date().getFullYear())
  const detail = useQuery({
    queryKey: ['platform.calendar.get', selected, year],
    queryFn: () => client.call<CalendarGetOutput>('platform.calendar.get', { name: selected, year }),
  })
  const [editing, setEditing] = useState<'create' | 'update'>()
  const [form] = Form.useForm<SettingsForm>()
  const [day, setDay] = useState<string>()
  const [dayForm] = Form.useForm<{ kind: 'default' | 'holiday' | 'workday'; note?: string }>()
  const [importing, setImporting] = useState(false)
  const [csv, setCsv] = useState('')
  const [replaceYear, setReplaceYear] = useState(false)

  const refresh = () =>
    Promise.all([
      qc.invalidateQueries({ queryKey: LIST_KEY }),
      qc.invalidateQueries({ queryKey: ['platform.calendar.get'] }),
    ])
  const cal = list.data?.items.find((c) => c.name === selected)
  const readonly = selected === 'always'

  const openSettings = (mode: 'create' | 'update') => {
    setEditing(mode)
    form.resetFields()
    if (mode === 'update' && cal) {
      form.setFieldsValue({
        name: cal.name,
        title: cal.title,
        timezone: cal.timezone,
        weekdays: cal.weekdays,
        hours: formatHours(cal.hours),
      })
    } else {
      form.setFieldsValue({ weekdays: [1, 2, 3, 4, 5], hours: '09:00-12:00, 13:00-18:00' })
    }
  }

  const saveSettings = async () => {
    const v = await form.validateFields()
    const hours = parseHours(v.hours)
    if (!hours) return
    const args = { name: v.name, title: v.title, timezone: v.timezone?.trim() ?? '', weekdays: v.weekdays, hours }
    void run(async () => {
      await client.call(editing === 'create' ? 'platform.calendar.create' : 'platform.calendar.update', args, idem())
      void message.success(t('workCalendar.saved'))
      setEditing(undefined)
      setSelected(v.name)
      await refresh()
    })
  }

  const pickDay = (date: string) => {
    if (readonly) return
    const d = detail.data?.days.find((x) => x.date === date)
    setDay(date)
    dayForm.setFieldsValue({ kind: d?.kind ?? 'default', note: d?.note ?? '' })
  }

  const saveDay = async () => {
    const v = await dayForm.validateFields()
    if (!day) return
    const args =
      v.kind === 'default'
        ? { name: selected, remove: [day] }
        : { name: selected, days: [{ date: day, kind: v.kind, ...(v.note?.trim() ? { note: v.note.trim() } : {}) }] }
    void run(async () => {
      await client.call('platform.calendar.set_days', args, idem())
      setDay(undefined)
      await refresh()
    })
  }

  const doImport = () =>
    run(async () => {
      const out = await client.call<{ imported: number }>(
        'platform.calendar.import',
        { name: selected, csv, ...(replaceYear ? { replaceYear: year } : {}) },
        idem(),
      )
      void message.success(t('workCalendar.imported', { count: out.imported }))
      setImporting(false)
      setCsv('')
      await refresh()
    })

  const remove = (name: string) =>
    run(async () => {
      await client.call('platform.calendar.delete', { name }, idem())
      void message.success(t('workCalendar.deleted'))
      setSelected('default')
      await refresh()
    })

  const error = list.error ?? detail.error
  return (
    <AdminPage
      title={t('workCalendar.title')}
      description={t('workCalendar.subtitle')}
      actions={
        <Button type="primary" onClick={() => openSettings('create')}>
          {t('workCalendar.create')}
        </Button>
      }
    >
      {error && <Alert type="error" showIcon title={errorText(t, error)} style={{ marginBottom: tokens.space[4] }} />}
      <Flex className="zk-calendars" gap={16} align="start" wrap>
        <Card
          title={t('workCalendar.list')}
          style={{ flex: `1 1 ${px(tokens.space[16] * 4.5)}`, maxWidth: tokens.space[16] * 5.5 }}
          styles={{ body: { padding: 0 } }}
        >
          <Table<CalendarInfo>
            size="small"
            rowKey="name"
            loading={list.isPending}
            dataSource={list.data?.items ?? []}
            pagination={false}
            showHeader={false}
            rowClassName={(r) => (r.name === selected ? 'ant-table-row-selected' : '')}
            onRow={(r) => ({
              onClick: () => setSelected(r.name),
              style: { cursor: 'pointer' },
              'data-calendar': r.name,
            })}
            columns={[
              {
                key: 'title',
                render: (_, r) => (
                  <Space orientation="vertical" size={0}>
                    <Space size={4}>
                      <Typography.Text strong>{r.title}</Typography.Text>
                      {r.builtin && <Tag>{t('workCalendar.builtin')}</Tag>}
                    </Space>
                    <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
                      {r.name}
                    </Typography.Text>
                  </Space>
                ),
              },
            ]}
          />
        </Card>
        <Card
          style={{ flex: `3 1 ${px(tokens.space[16] * 9)}` }}
          title={cal ? `${cal.title}（${cal.name}）` : selected}
          extra={
            cal && (
              <Space wrap>
                <InputNumber
                  aria-label={t('workCalendar.year', { year })}
                  value={year}
                  min={1970}
                  max={2200}
                  onChange={(v) => v && setYear(v)}
                  style={{ width: tokens.space[12] * 2 }}
                />
                {!readonly && (
                  <>
                    <Button onClick={() => setImporting(true)}>{t('workCalendar.import')}</Button>
                    <Button onClick={() => openSettings('update')}>{t('workCalendar.edit')}</Button>
                  </>
                )}
                {!cal.builtin && (
                  <ConfirmButton
                    danger
                    confirm={{ title: t('workCalendar.deleteConfirm') }}
                    onConfirm={() => void remove(cal.name)}
                  >
                    {t('workCalendar.delete')}
                  </ConfirmButton>
                )}
              </Space>
            )
          }
        >
          {cal && <CalendarSummary cal={cal} />}
          {readonly ? (
            <Typography.Text type="secondary">{t('workCalendar.alwaysReadonly')}</Typography.Text>
          ) : (
            cal && <YearView year={year} weekdays={cal.weekdays} days={detail.data?.days ?? []} onPick={pickDay} />
          )}
        </Card>
      </Flex>

      <Modal
        open={editing !== undefined}
        title={editing === 'create' ? t('workCalendar.create') : t('workCalendar.edit')}
        onCancel={() => setEditing(undefined)}
        onOk={() => void saveSettings()}
        okText={t('common.save')}
        cancelText={t('common.cancel')}
        okButtonProps={{ loading: busy }}
        forceRender
      >
        <Form form={form} layout="vertical">
          <Form.Item
            name="name"
            label={t('workCalendar.name')}
            extra={t('workCalendar.nameHint')}
            rules={[{ required: true }, { pattern: /^[a-z][a-z0-9_]{0,39}$/, message: t('workCalendar.nameHint') }]}
          >
            <Input disabled={editing === 'update'} />
          </Form.Item>
          <Form.Item name="title" label={t('workCalendar.titleLabel')} rules={[{ required: true }, { max: 100 }]}>
            <Input />
          </Form.Item>
          <Form.Item name="weekdays" label={t('workCalendar.weekdays')} rules={[{ required: true }]}>
            <Checkbox.Group options={WEEKDAYS.map((d) => ({ value: d, label: t(`workCalendar.wd.d${d}`) }))} />
          </Form.Item>
          <Form.Item
            name="hours"
            label={t('workCalendar.hours')}
            extra={t('workCalendar.hoursHint')}
            rules={[
              { required: true },
              {
                validator: (_, v: string) =>
                  parseHours(v ?? '')?.length
                    ? Promise.resolve()
                    : Promise.reject(new Error(t('workCalendar.invalidHours'))),
              },
            ]}
          >
            <Input />
          </Form.Item>
          <Form.Item name="timezone" label={t('workCalendar.timezone')}>
            <Select
              allowClear
              placeholder={t('workCalendar.timezoneServer')}
              options={[
                'Asia/Shanghai',
                'Asia/Hong_Kong',
                'Asia/Singapore',
                'Asia/Tokyo',
                'Europe/London',
                'America/New_York',
                'UTC',
              ].map((z) => ({ value: z, label: z }))}
            />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        open={day !== undefined}
        title={day}
        onCancel={() => setDay(undefined)}
        onOk={() => void saveDay()}
        okText={t('common.save')}
        cancelText={t('common.cancel')}
        okButtonProps={{ loading: busy }}
        forceRender
      >
        <Form form={dayForm} layout="vertical">
          <Form.Item name="kind" label={t('workCalendar.dayKind')}>
            <Radio.Group
              options={(['default', 'holiday', 'workday'] as const).map((k) => ({
                value: k,
                label: t(`workCalendar.dayKinds.${k}`),
              }))}
            />
          </Form.Item>
          <Form.Item name="note" label={t('workCalendar.note')} rules={[{ max: 100 }]}>
            <Input />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        open={importing}
        title={t('workCalendar.importTitle')}
        onCancel={() => setImporting(false)}
        onOk={() => void doImport()}
        okText={t('workCalendar.import')}
        cancelText={t('common.cancel')}
        okButtonProps={{ loading: busy, disabled: !csv.trim() }}
      >
        <Typography.Paragraph type="secondary">{t('workCalendar.importHint')}</Typography.Paragraph>
        <Input.TextArea
          aria-label={t('workCalendar.importTitle')}
          rows={10}
          value={csv}
          onChange={(e) => setCsv(e.target.value)}
          placeholder={t('workCalendar.importSample')}
        />
        <Checkbox
          checked={replaceYear}
          onChange={(e) => setReplaceYear(e.target.checked)}
          style={{ marginTop: tokens.space[3] }}
        >
          {t('workCalendar.importReplace', { year })}
        </Checkbox>
      </Modal>
    </AdminPage>
  )
}
