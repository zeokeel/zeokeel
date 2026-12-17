// MCP Apps 页面视图：create / update / 流转表单与审批卡片（第 12.8 节）。
// 页面不嵌入记录数据与令牌：初值来自宿主转发的工具参数，提交经宿主代发 tools/call（不算人工确认）。
import { useTranslation } from '@zeokeel/i18n'
import { SchemaForm } from '@zeokeel/jsonforms-antd'
import { Alert, Button, Card, Input, Space, Typography } from 'antd'
import { useEffect, useReducer, useState } from 'react'
import type { ObjectSchema } from '../schema.ts'
import { defaultUiSchema } from '../uischema.ts'
import type { McpAppBridge } from './bridge.ts'
import { decideArgs, formSchemaOf, type McpAppConfig, type ResultView, submitArgs } from './config.ts'
import { initialState, inputEvent, type McpAppEvent, type McpAppState, reduce } from './state.ts'

export interface McpAppViewProps {
  config: McpAppConfig
  state: McpAppState
  onChange: (data: Record<string, unknown>) => void
  onSubmit: (args: Record<string, unknown>) => void
}

function Result({ r }: { r: ResultView }) {
  const { t } = useTranslation()
  const body = r.ok && !r.text && r.data ? JSON.stringify(r.data, null, 2) : r.text
  return (
    <Alert
      type={r.ok ? 'success' : 'error'}
      showIcon
      title={t(r.ok ? 'mcpApp.succeeded' : 'mcpApp.failed')}
      description={body ? <Typography.Text style={{ whiteSpace: 'pre-wrap' }}>{body}</Typography.Text> : undefined}
    />
  )
}

function ApprovalCard({ state, onSubmit }: Pick<McpAppViewProps, 'state' | 'onSubmit'>) {
  const { t } = useTranslation()
  const [comment, setComment] = useState('')
  const taskId = typeof state.data.taskId === 'string' ? state.data.taskId : ''
  if (!taskId) return <Typography.Text type="secondary">{t('mcpApp.waiting')}</Typography.Text>
  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      <Input.TextArea
        aria-label={t('mcpApp.comment')}
        placeholder={t('mcpApp.comment')}
        autoSize={{ minRows: 2, maxRows: 6 }}
        value={comment}
        onChange={(e) => setComment(e.target.value)}
      />
      <Space>
        <Button
          type="primary"
          data-action="approve"
          loading={state.submitting}
          onClick={() => onSubmit(decideArgs(taskId, 'approve', comment))}
        >
          {t('mcpApp.approve')}
        </Button>
        <Button
          danger
          data-action="reject"
          disabled={state.submitting}
          onClick={() => onSubmit(decideArgs(taskId, 'reject', comment))}
        >
          {t('mcpApp.reject')}
        </Button>
      </Space>
    </Space>
  )
}

/** McpAppView：无状态视图（状态见 state.ts）。 */
export function McpAppView({ config, state, onChange, onSubmit }: McpAppViewProps) {
  const { t } = useTranslation()
  const schema = formSchemaOf(config.inputSchema) as ObjectSchema
  return (
    <Card size="small" title={config.title}>
      <Space orientation="vertical" style={{ width: '100%' }}>
        {state.result && <Result r={state.result} />}
        {config.kind === 'approval' ? (
          <ApprovalCard state={state} onSubmit={onSubmit} />
        ) : (
          <>
            <SchemaForm
              schema={schema}
              uischema={defaultUiSchema(schema)}
              data={state.data}
              config={{ object: '', mode: 'create' }}
              validationMode={state.submitted ? 'ValidateAndShow' : 'ValidateAndHide'}
              onChange={(d) => onChange(d)}
            />
            <Button type="primary" data-action="submit" loading={state.submitting} onClick={() => onSubmit(state.data)}>
              {t('mcpApp.submit')}
            </Button>
          </>
        )}
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          {t('mcpApp.hint')}
        </Typography.Text>
      </Space>
    </Card>
  )
}

/** McpApp：连接宿主，接收工具参数与结果，提交时经宿主调用工具。 */
export function McpApp({
  config,
  bridge,
  pending,
}: {
  config: McpAppConfig
  bridge: McpAppBridge
  /** 挂载前缓存的宿主通知（bufferHostEvents().drain）。 */
  pending?: () => McpAppEvent[]
}) {
  const [state, dispatch] = useReducer(
    (s: McpAppState, e: McpAppEvent) => reduce(s, e, config.inputSchema),
    undefined,
    initialState,
  )
  useEffect(() => {
    const offs = [
      bridge.on('ui/notifications/tool-input', (p) => dispatch(inputEvent(p))),
      bridge.on('ui/notifications/tool-result', (r) => dispatch({ type: 'result', result: r })),
    ]
    for (const e of pending?.() ?? []) dispatch(e)
    return () => {
      for (const off of offs) off()
    }
  }, [bridge, pending])
  const submit = (args: Record<string, unknown>) => {
    dispatch({ type: 'submit' })
    bridge.callTool(config.tool, submitArgs(args, config.inputSchema)).then(
      (result) => dispatch({ type: 'result', result }),
      (e: unknown) => dispatch({ type: 'error', message: e instanceof Error ? e.message : String(e) }),
    )
  }
  return (
    <McpAppView
      config={config}
      state={state}
      onChange={(data) => dispatch({ type: 'change', data })}
      onSubmit={submit}
    />
  )
}
