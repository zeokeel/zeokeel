// "运行环境" 页 "软件源" 标签（第 20.9.1 节，ADR-418）：显示员工沙箱当前使用的 npm 源与 PyPI 源，可改为企业私有源或恢复默认。
// 只有平台管理员可见（RuntimePage 已做角色守卫），员工侧不出现。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { ErrorState, StatusTag, tokens } from '@zeokeel/ui'
import { Button, Card, Input, Skeleton, Space, Typography } from 'antd'
import { useEffect, useState } from 'react'
import { idem, useAction } from '../../shared/useAction.ts'
import {
  getRuntimeMirrors,
  MIRROR_DEFAULTS,
  MIRROR_FIELDS,
  MIRROR_KEYS,
  type MirrorField,
  type MirrorsForm,
  mirrorsErrors,
  mirrorsFrom,
  RUNTIME_MIRRORS_QUERY_KEY,
  saveRuntimeMirrors,
} from './runtimeMirrors.ts'

export interface RuntimeMirrorsViewProps {
  saved: MirrorsForm
  form: MirrorsForm
  errors: readonly MirrorField[]
  dirty: boolean
  busy: boolean
  onChange: (field: MirrorField, value: string) => void
  onReset: () => void
  onSave: () => void
}

export function RuntimeMirrorsView({
  saved,
  form,
  errors,
  dirty,
  busy,
  onChange,
  onReset,
  onSave,
}: RuntimeMirrorsViewProps) {
  const { t } = useTranslation()
  const formIsDefault = MIRROR_FIELDS.every((f) => form[f].trim() === MIRROR_DEFAULTS[f])
  return (
    <div data-zk="runtime-mirrors" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4] }}>
      <Typography.Paragraph type="secondary" style={{ margin: 0 }}>
        {t('runtimeMirrors.intro')}
      </Typography.Paragraph>
      {MIRROR_FIELDS.map((f) => {
        const custom = saved[f] !== MIRROR_DEFAULTS[f]
        const bad = errors.includes(f)
        return (
          <div key={f} data-field={f} style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}>
            <Space size={tokens.space[2]} wrap>
              <span style={{ fontWeight: tokens.font.weight.medium }}>{t(`runtimeMirrors.${f}`)}</span>
              <StatusTag tone={custom ? 'accent' : 'neutral'}>
                {custom ? t('runtimeMirrors.custom') : t('runtimeMirrors.default')}
              </StatusTag>
            </Space>
            <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
              {t(`runtimeMirrors.${f}Desc`)}
            </Typography.Text>
            <Typography.Text style={{ fontSize: tokens.font.size.xs, wordBreak: 'break-all' }}>
              {t('runtimeMirrors.current')}
              <Typography.Text code copyable={{ text: saved[f] }}>
                {saved[f]}
              </Typography.Text>
            </Typography.Text>
            <Input
              data-setting={MIRROR_KEYS[f]}
              aria-label={t(`runtimeMirrors.${f}`)}
              inputMode="url"
              spellCheck={false}
              autoComplete="off"
              status={bad ? 'error' : undefined}
              placeholder={MIRROR_DEFAULTS[f]}
              style={{ maxWidth: 560 }}
              value={form[f]}
              onChange={(e) => onChange(f, e.target.value)}
            />
            <Typography.Text type={bad ? 'danger' : 'secondary'} style={{ fontSize: tokens.font.size.xs }}>
              {bad ? t('runtimeMirrors.invalid') : t('runtimeMirrors.defaultIs', { url: MIRROR_DEFAULTS[f] })}
            </Typography.Text>
          </div>
        )
      })}
      <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
        {t('runtimeMirrors.effect')}
      </Typography.Text>
      <Space wrap size={tokens.space[2]}>
        <Button
          type="primary"
          data-action="runtime-mirrors-save"
          disabled={!dirty || errors.length > 0}
          loading={busy}
          onClick={onSave}
        >
          {t('runtimeMirrors.save')}
        </Button>
        <Button data-action="runtime-mirrors-reset" disabled={busy || formIsDefault} onClick={onReset}>
          {t('runtimeMirrors.reset')}
        </Button>
      </Space>
    </div>
  )
}

export function RuntimeMirrorsCard() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { run, busy, message } = useAction()
  const q = useQuery({
    queryKey: RUNTIME_MIRRORS_QUERY_KEY,
    queryFn: ({ signal }) => getRuntimeMirrors(client, { signal }),
    retry: false,
  })
  const saved = mirrorsFrom(q.data?.settings)
  const savedKey = JSON.stringify(saved)
  const [form, setForm] = useState<MirrorsForm>(saved)
  // 只在已保存的值变化时重置表单
  useEffect(() => setForm(JSON.parse(savedKey) as MirrorsForm), [savedKey])
  const dirty = MIRROR_FIELDS.some((f) => form[f].trim() !== saved[f])
  const save = () =>
    void run(async () => {
      await saveRuntimeMirrors(client, form, idem())
      void message.success(t('runtimeMirrors.saved'))
      void qc.invalidateQueries({ queryKey: RUNTIME_MIRRORS_QUERY_KEY })
    })
  return (
    <Card data-zk="runtime-mirrors-card" title={t('runtimeMirrors.title')}>
      {q.isPending ? (
        <Skeleton active title={false} paragraph={{ rows: 4 }} />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <RuntimeMirrorsView
          saved={saved}
          form={form}
          errors={mirrorsErrors(form)}
          dirty={dirty}
          busy={busy}
          onChange={(f, v) => setForm((cur) => ({ ...cur, [f]: v }))}
          onReset={() => setForm({ ...MIRROR_DEFAULTS })}
          onSave={save}
        />
      )}
    </Card>
  )
}
