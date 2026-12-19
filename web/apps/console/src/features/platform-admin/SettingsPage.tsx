import { ArrowRightOutlined, RightOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { SettingsGetOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText, tokens } from '@zeokeel/ui'
import {
  Alert,
  Button,
  Card,
  Descriptions,
  Form,
  Input,
  InputNumber,
  Modal,
  Select,
  Space,
  Table,
  Typography,
} from 'antd'
import { useState } from 'react'
import { Link } from 'react-router'
import { useApps } from '../../shared/apps.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import { AdminPage } from './AdminPage.tsx'
import { NotifyChannelsCard } from './NotifyChannelsCard.tsx'
import {
  formatSettingValue,
  parseSettingValue,
  type RoleQuotaRow,
  roleQuotaRows,
  type SettingRow,
  type SettingType,
  settingDefaultKey,
  settingHintKey,
  settingLabelKey,
  settingRows,
  settingValueLabelKey,
  systemSettingRows,
} from './settings.ts'

interface Editing {
  row: SettingRow
  input: unknown
}

/** 编辑时的初始输入：数字类为数字，列表为数组，其他为文本。 */
function initialInput(r: SettingRow): unknown {
  if (r.value === undefined) return r.type === 'stringList' || r.type === 'roleQuota' ? [] : undefined
  if (r.type === 'stringList') return Array.isArray(r.value) ? r.value : []
  if (r.type === 'roleQuota') return roleQuotaRows(r.value)
  if (r.type === 'wordList') return Array.isArray(r.value) ? r.value.join('\n') : ''
  if (r.type === 'number' || r.type === 'integer') return typeof r.value === 'number' ? r.value : undefined
  if (r.type === 'passwordPolicy') {
    const n = formatSettingValue(r.value, r.type)
    return n ? Number(n) : undefined
  }
  return formatSettingValue(r.value, r.type)
}

/** 按角色的每日导出上限：每行选择应用、填写角色名与行数（不手写 JSON）。 */
function RoleQuotaInput({ value, onChange }: { value: RoleQuotaRow[]; onChange: (v: RoleQuotaRow[]) => void }) {
  const { t } = useTranslation()
  const apps = useApps()
  const set = (i: number, patch: Partial<RoleQuotaRow>) =>
    onChange(value.map((r, j) => (j === i ? { ...r, ...patch } : r)))
  return (
    <Space orientation="vertical" style={{ width: '100%' }} data-zk="role-quota">
      {value.map((r, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: 行没有稳定 ID，按位置编辑
        <Space.Compact key={i} style={{ width: '100%' }}>
          <Select
            aria-label={t('admin.setting.roleQuota.app')}
            placeholder={t('admin.setting.roleQuota.app')}
            style={{ width: '40%' }}
            showSearch
            value={r.app || undefined}
            options={(apps.data ?? []).map((a) => ({ value: a.key, label: a.name }))}
            onChange={(v: string) => set(i, { app: v })}
          />
          <Input
            aria-label={t('admin.setting.roleQuota.role')}
            placeholder={t('admin.setting.roleQuota.role')}
            style={{ width: '30%' }}
            value={r.role}
            onChange={(e) => set(i, { role: e.target.value })}
          />
          <InputNumber
            aria-label={t('admin.setting.roleQuota.rows')}
            placeholder={t('admin.setting.roleQuota.rows')}
            style={{ width: '30%' }}
            min={1}
            precision={0}
            value={r.rows ?? null}
            onChange={(n) => set(i, { rows: n ?? undefined })}
          />
          <Button
            aria-label={t('admin.setting.roleQuota.remove')}
            onClick={() => onChange(value.filter((_, j) => j !== i))}
          >
            {t('admin.setting.roleQuota.remove')}
          </Button>
        </Space.Compact>
      ))}
      <Button onClick={() => onChange([...value, { app: '', role: '', rows: undefined }])}>
        {t('admin.setting.roleQuota.add')}
      </Button>
    </Space>
  )
}

/** 按设置类型给出输入控件。 */
function SettingInput({
  type,
  id,
  value,
  onChange,
}: {
  type: SettingType
  id: string
  value: unknown
  onChange: (v: unknown) => void
}) {
  const { t } = useTranslation()
  switch (type) {
    case 'number':
    case 'integer':
    case 'passwordPolicy':
      return (
        <InputNumber
          id={id}
          style={{ width: tokens.control.width.md }}
          min={type === 'passwordPolicy' ? 10 : type === 'integer' ? 1 : 0}
          precision={type === 'number' ? undefined : 0}
          value={typeof value === 'number' ? value : null}
          onChange={(v) => onChange(v ?? undefined)}
        />
      )
    case 'stringList':
      return (
        <Select
          id={id}
          mode="tags"
          style={{ width: '100%' }}
          tokenSeparators={[',', '，', ' ']}
          open={false}
          value={Array.isArray(value) ? (value as string[]) : []}
          onChange={(v) => onChange(v)}
        />
      )
    case 'wordList':
      return (
        <Input.TextArea
          id={id}
          data-zk="word-list"
          placeholder={t('admin.setting.wordsPlaceholder')}
          autoSize={{ minRows: 6, maxRows: 20 }}
          value={typeof value === 'string' ? value : ''}
          onChange={(e) => onChange(e.target.value)}
        />
      )
    case 'roleQuota':
      return <RoleQuotaInput value={Array.isArray(value) ? (value as RoleQuotaRow[]) : []} onChange={onChange} />
    case 'json':
      return (
        <Input.TextArea
          id={id}
          autoSize={{ minRows: 3, maxRows: 16 }}
          style={{ fontFamily: tokens.font.familyMono }}
          value={typeof value === 'string' ? value : ''}
          onChange={(e) => onChange(e.target.value)}
        />
      )
    default:
      return (
        <Input
          id={id}
          style={type === 'duration' ? { width: tokens.control.width.md } : undefined}
          value={typeof value === 'string' ? value : ''}
          onChange={(e) => onChange(e.target.value)}
        />
      )
  }
}

/**
 * /admin/settings：站点设置（platform.settings.get / update，第 15.1.2 节）。
 * 只列出规格定义的可调整设置，各按类型编辑；deployment_id 等系统设置只读显示；
 * 通知渠道、AI 模型、MCP 客户端策略各有专门页面。
 */
export function SettingsPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const [editing, setEditing] = useState<Editing>()
  const [invalid, setInvalid] = useState(false)
  const q = useQuery({
    queryKey: ['platform.settings.get'],
    queryFn: ({ signal }) => client.call<SettingsGetOutput>('platform.settings.get', {}, { signal }),
  })
  const label = (key: string) => t(settingLabelKey(key), { defaultValue: key })
  const hint = (key: string) => t(settingHintKey(key), { defaultValue: '' })
  const save = () => {
    if (!editing) return
    const parsed = parseSettingValue(editing.input, editing.row.type, editing.row.value)
    if (!parsed.ok) return setInvalid(true)
    void run(async () => {
      await client.call('platform.settings.update', { key: editing.row.key, value: parsed.value }, idem())
      void message.success(t('admin.saved'))
      setEditing(undefined)
      await qc.invalidateQueries({ queryKey: ['platform.settings.get'] })
    })
  }
  const rows = q.data ? settingRows(q.data.settings) : []
  const edit = (r: (typeof rows)[number]) => {
    setInvalid(false)
    setEditing({ row: r, input: initialInput(r) })
  }
  const system = q.data ? systemSettingRows(q.data.settings) : []
  return (
    <AdminPage title={t('admin.settings')}>
      <Space orientation="vertical" style={{ width: '100%' }}>
        <Card>
          {q.error && <Alert type="error" showIcon title={errorText(t, q.error)} />}
          <Alert
            type="info"
            showIcon
            data-zk="ai-settings-link"
            style={{ marginBottom: tokens.space[4] }}
            title={t('aiModel.settingsLink')}
            action={
              <Link to="/admin/models">
                {t('aiModel.settingsLinkAction')} <ArrowRightOutlined aria-hidden="true" />
              </Link>
            }
          />
          <Table
            size="middle"
            rowKey="key"
            loading={q.isPending}
            dataSource={rows}
            pagination={false}
            onRow={(r) => ({ onClick: () => edit(r), style: { cursor: 'pointer' } })}
            columns={[
              {
                key: 'key',
                title: t('admin.setting.name'),
                render: (_, r) => (
                  <>
                    <div>{label(r.key)}</div>
                    {hint(r.key) && <Typography.Text type="secondary">{hint(r.key)}</Typography.Text>}
                  </>
                ),
              },
              {
                key: 'value',
                title: t('admin.setting.value'),
                render: (_, r) =>
                  r.set ? (
                    <Typography.Text style={{ whiteSpace: 'pre-wrap' }}>
                      {formatSettingValue(r.value, r.type)}
                    </Typography.Text>
                  ) : (
                    <Typography.Text type="secondary" style={{ whiteSpace: 'nowrap' }}>
                      {t(settingDefaultKey(r.key), { defaultValue: t('admin.setting.unset') })}
                    </Typography.Text>
                  ),
              },
              {
                key: 'actions',
                width: 48,
                align: 'right',
                // 整行可点编辑；行尾只留一个箭头（键盘与读屏仍可用 "编辑 <设置名>"），不再每行一个 "编辑" 按钮（ADR-140）
                render: (_, r) => (
                  <Button
                    type="text"
                    size="small"
                    icon={<RightOutlined />}
                    aria-label={`${t('admin.edit')} ${label(r.key)}`}
                    title={t('admin.edit')}
                    onClick={(e) => {
                      e.stopPropagation()
                      edit(r)
                    }}
                  />
                ),
              },
            ]}
          />
          <Modal
            open={editing !== undefined}
            title={editing ? label(editing.row.key) : ''}
            onCancel={() => setEditing(undefined)}
            onOk={save}
            okText={t('common.save')}
            cancelText={t('common.cancel')}
            okButtonProps={{ loading: busy }}
            destroyOnHidden
          >
            {editing && (
              <Form layout="vertical">
                <Form.Item
                  label={t(settingValueLabelKey(editing.row.type))}
                  htmlFor="setting-value"
                  extra={hint(editing.row.key) || undefined}
                  validateStatus={invalid ? 'error' : undefined}
                  help={
                    invalid
                      ? t(`admin.setting.invalidType.${editing.row.type}`, { defaultValue: t('admin.setting.invalid') })
                      : undefined
                  }
                >
                  <SettingInput
                    id="setting-value"
                    type={editing.row.type}
                    value={editing.input}
                    onChange={(v) => {
                      setInvalid(false)
                      setEditing({ ...editing, input: v })
                    }}
                  />
                </Form.Item>
              </Form>
            )}
          </Modal>
        </Card>
        <NotifyChannelsCard />
        {system.length > 0 && (
          <Card title={t('admin.setting.systemTitle')}>
            <Typography.Paragraph type="secondary">{t('admin.setting.systemHint')}</Typography.Paragraph>
            <Descriptions
              bordered
              size="small"
              column={1}
              items={system.map((r) => ({
                key: r.key,
                label: label(r.key),
                children: (
                  <Typography.Text copyable>
                    {typeof r.value === 'string' ? r.value : JSON.stringify(r.value)}
                  </Typography.Text>
                ),
              }))}
            />
          </Card>
        )}
      </Space>
    </AdminPage>
  )
}
