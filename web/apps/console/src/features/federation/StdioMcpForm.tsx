import { DeleteOutlined, PlusOutlined } from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText, tokens } from '@zeokeel/ui'
import { Alert, Button, Collapse, Form, Input, InputNumber, Select, Space, Typography } from 'antd'
import { useEffect, useId, useRef, useState } from 'react'
import type { PersonalMcpServer } from './myMcp.ts'
import { mergeParsedEnv, type StdioDraft, type StdioParse, stdioErrors } from './myMcpStdio.ts'

type FieldKey = 'input' | 'env' | 'timeout'

/**
 * 在电脑环境里运行的连接的表单（第 23.5.8 节，ADR-413）：启动命令或粘贴的配置 → 平台识别类型（边输入边识别），
 * 环境变量（值不回显），更多设置里是离线安装包与等待时间。添加向导与修改抽屉共用。
 */
export function StdioMcpForm({
  d,
  set,
  touched,
  editing,
  disabled = false,
  onRemote,
}: {
  d: StdioDraft
  set: (patch: Partial<StdioDraft>) => void
  touched: boolean
  editing?: PersonalMcpServer
  disabled?: boolean
  /** 粘贴的是网络地址：切换到"网络地址"方式。 */
  onRemote?: (url: string) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const [parsed, setParsed] = useState<StdioParse | null>(null)
  const [parseErr, setParseErr] = useState<string | null>(null)
  const [detecting, setDetecting] = useState(false)
  const latest = useRef({ d, set })
  latest.current = { d, set }
  const uid = useId()
  // 字段标题与输入框关联（label for / id），读屏软件能读出字段名（r7 遗留 1）
  const fid = (k: string) => `${uid}-${k}`
  const errs = stdioErrors(d)
  const show = (k: FieldKey) => (touched && errs[k] ? t(errs[k] as string) : undefined)

  useEffect(() => {
    const input = d.input.trim()
    if (!input) {
      setParsed(null)
      setParseErr(null)
      return
    }
    let stale = false
    const timer = setTimeout(() => {
      setDetecting(true)
      client
        .call<StdioParse>('platform.federation.mine.stdio.parse', { input, ...(d.pick ? { pick: d.pick } : {}) })
        .then((r) => {
          if (stale) return
          setParsed(r)
          setParseErr(null)
          const cur = latest.current
          const merged = mergeParsedEnv(cur.d.env, r.env ?? {})
          if (merged.length !== cur.d.env.filter((x) => x.name.trim() || x.value).length) cur.set({ env: merged })
        })
        .catch((e: unknown) => {
          if (stale) return
          setParsed(null)
          setParseErr(errorText(t, e))
        })
        .finally(() => {
          if (!stale) setDetecting(false)
        })
    }, 400)
    return () => {
      stale = true
      clearTimeout(timer)
    }
  }, [client, d.input, d.pick, t])

  const rows = d.env.length > 0 ? d.env : [{ name: '', value: '' }]
  const kindText = parsed?.kind ? t(`myMcp.stdio.kinds.${parsed.kind}`, { pkg: parsed.package ?? '' }) : ''
  const installDir = editing?.stdio?.installDir ?? parsed?.installDir ?? ''

  return (
    <Form layout="vertical" requiredMark="optional" disabled={disabled} data-zk="my-mcp-stdio-form">
      <Form.Item label={t('myMcp.field.title')} htmlFor={fid('title')}>
        <Input
          id={fid('title')}
          data-field="title"
          value={d.title}
          maxLength={100}
          placeholder={parsed?.title || t('myMcp.field.titlePh')}
          onChange={(e) => set({ title: e.target.value })}
        />
      </Form.Item>
      <Form.Item
        label={t('myMcp.stdio.command')}
        htmlFor={fid('command')}
        required
        validateStatus={show('input') ? 'error' : ''}
        help={show('input')}
        extra={t('myMcp.stdio.commandHelp')}
      >
        <Input.TextArea
          id={fid('command')}
          data-field="command"
          value={d.input}
          autoSize={{ minRows: 2, maxRows: 10 }}
          spellCheck={false}
          autoComplete="off"
          style={{ fontFamily: tokens.font.familyMono, fontSize: tokens.font.size.xs }}
          placeholder="npx -y @modelcontextprotocol/server-filesystem /mnt/workspace"
          onChange={(e) => set({ input: e.target.value, pick: '' })}
        />
      </Form.Item>
      {d.input.trim() !== '' && (
        <div data-zk="my-mcp-stdio-detect" style={{ marginTop: -tokens.space[2], marginBottom: tokens.space[3] }}>
          {parseErr ? (
            <Alert type="error" showIcon title={parseErr} />
          ) : parsed?.remoteUrl ? (
            <Alert
              type="warning"
              showIcon
              title={t('myMcp.stdio.remote')}
              action={
                onRemote ? (
                  <Button size="small" onClick={() => onRemote(parsed.remoteUrl ?? '')}>
                    {t('myMcp.stdio.modeRemote')}
                  </Button>
                ) : undefined
              }
            />
          ) : parsed?.kind ? (
            <Alert
              type="info"
              showIcon
              data-kind={parsed.kind}
              title={t('myMcp.stdio.detectedTitle', { what: kindText })}
              description={
                parsed.needsInstall
                  ? t('myMcp.stdio.willInstall', {
                      dir: installDir.replace('/mnt/workspace/', '').replace('<短名>', '…'),
                    })
                  : t('myMcp.stdio.noInstall')
              }
            />
          ) : detecting ? (
            <Typography.Text type="secondary">{t('myMcp.stdio.detecting')}</Typography.Text>
          ) : null}
        </div>
      )}
      {parsed && parsed.choices.length > 1 && (
        <Form.Item label={t('myMcp.stdio.pick')} htmlFor={fid('pick')}>
          <Select
            id={fid('pick')}
            data-field="pick"
            value={d.pick || parsed.title}
            options={parsed.choices.map((c) => ({ value: c, label: c }))}
            onChange={(v) => set({ pick: v })}
          />
        </Form.Item>
      )}
      <Form.Item
        label={t('myMcp.stdio.env')}
        htmlFor={fid('env-name-0')}
        validateStatus={show('env') ? 'error' : ''}
        help={show('env')}
        extra={t('myMcp.stdio.envHelp')}
      >
        <div style={{ display: 'grid', gap: tokens.space[2] }}>
          {rows.map((r, i) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: 键值行无稳定 ID
            <Space.Compact key={i} style={{ width: '100%' }}>
              <Input
                id={fid(`env-name-${i}`)}
                aria-label={`${t('myMcp.stdio.envName')} ${i + 1}`}
                data-field={`env-name-${i}`}
                style={{ width: '42%', fontFamily: tokens.font.familyMono }}
                placeholder={t('myMcp.stdio.envName')}
                value={r.name}
                spellCheck={false}
                onChange={(e) => {
                  const next = rows.slice()
                  next[i] = { ...r, name: e.target.value, keep: false }
                  set({ env: next })
                }}
              />
              <Input.Password
                id={fid(`env-value-${i}`)}
                aria-label={`${t('myMcp.stdio.envValue')} ${i + 1}`}
                data-field={`env-value-${i}`}
                autoComplete="new-password"
                placeholder={r.keep ? t('myMcp.stdio.envKeep') : t('myMcp.stdio.envValue')}
                value={r.value}
                onChange={(e) => {
                  const next = rows.slice()
                  next[i] = { ...r, value: e.target.value }
                  set({ env: next })
                }}
              />
              <Button
                aria-label={t('myMcp.stdio.envRemove')}
                icon={<DeleteOutlined />}
                onClick={() => set({ env: rows.filter((_, j) => j !== i) })}
              />
            </Space.Compact>
          ))}
          <Button
            size="small"
            icon={<PlusOutlined />}
            style={{ justifySelf: 'start' }}
            data-action="my-mcp-env-add"
            onClick={() => set({ env: [...rows, { name: '', value: '' }] })}
          >
            {t('myMcp.stdio.envAdd')}
          </Button>
        </div>
      </Form.Item>
      <Collapse
        ghost
        size="small"
        data-zk="my-mcp-stdio-advanced"
        defaultActiveKey={editing && (editing.stdio?.offline.length ?? 0) > 0 ? ['more'] : []}
        items={[
          {
            key: 'more',
            label: t('myMcp.stdio.advanced'),
            forceRender: true,
            children: (
              <>
                <Form.Item
                  label={t('myMcp.stdio.offline')}
                  htmlFor={fid('offline')}
                  extra={t('myMcp.stdio.offlineHelp')}
                >
                  <Input.TextArea
                    id={fid('offline')}
                    data-field="offline"
                    value={d.offline}
                    autoSize={{ minRows: 1, maxRows: 6 }}
                    spellCheck={false}
                    style={{ fontFamily: tokens.font.familyMono, fontSize: tokens.font.size.xs }}
                    placeholder="uploads/server.tgz"
                    onChange={(e) => set({ offline: e.target.value })}
                  />
                </Form.Item>
                <Form.Item
                  label={t('myMcp.stdio.timeout')}
                  htmlFor={fid('timeout')}
                  validateStatus={show('timeout') ? 'error' : ''}
                  help={show('timeout')}
                  extra={t('myMcp.stdio.timeoutHelp')}
                >
                  <InputNumber
                    id={fid('timeout')}
                    data-field="timeout"
                    min={5}
                    max={600}
                    placeholder="60"
                    value={d.timeoutSec}
                    onChange={(v) => set({ timeoutSec: typeof v === 'number' ? v : null })}
                  />
                </Form.Item>
              </>
            ),
          },
        ]}
      />
    </Form>
  )
}
