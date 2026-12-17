// 单据转换对话框（ADR-066，第 12.3.4 节）：列出源单据中还有可转数量的明细，可改本次数量（不超过可转数量），
// 确认后调用 <app>.<源对象>.<转换名>，成功后打开生成的单据。

import { useQuery } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { errorText } from '@zeokeel/ui'
import { Alert, InputNumber, Modal, Skeleton, Table, Typography } from 'antd'
import { useEffect, useMemo, useState } from 'react'
import type { NamedAction } from './actions.ts'
import { useApiClient } from './context.tsx'
import { type ConversionRow, conversionArgs, conversionRows } from './conversion.ts'
import { capabilityId } from './data.ts'
import { formatValue } from './format.ts'
import { useRefTitles } from './LinesTable.tsx'
import { loadRecord } from './loaders.ts'
import type { UiManifest } from './manifest.ts'
import { fieldsOf } from './schema.ts'
import { classifySubmitError } from './submit.ts'
import { useFormatOptions } from './useFormat.ts'

export interface ConversionDialogProps {
  app: string
  m: UiManifest
  action: NamedAction
  /** 源单据 ID。 */
  id: string
  onCancel: () => void
  /** 转换成功：生成的单据。 */
  onDone: (object: string, id: string) => void
}

export function ConversionDialog({ app, m, action: a, id, onCancel, onDone }: ConversionDialogProps) {
  const { t } = useTranslation()
  const client = useApiClient()
  const fmt = useFormatOptions()
  const from = a.object ?? ''
  const target = (a.to && (m.objects[a.to]?.title ?? a.to)) || ''
  const rec = useQuery({
    queryKey: ['get', app, from, id],
    queryFn: ({ signal }) => loadRecord(client, m, app, from, id, signal),
  })
  const [rows, setRows] = useState<ConversionRow[] | undefined>()
  useEffect(() => {
    if (rec.data && rows === undefined) setRows(a.lines ? conversionRows(a, rec.data) : [])
  }, [rec.data, rows, a])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()

  // 明细列：明细对象的显示名字段，否则第一个文本字段
  const childName = m.objects[from]?.compositions?.find((c) => c.name === a.lines?.from)?.object
  const child = childName ? m.objects[childName] : undefined
  const label = useMemo(() => {
    const fs = child ? fieldsOf(child.schema) : []
    return fs.find((f) => f.name === child?.titleField) ?? fs.find((f) => f.type === 'text') ?? fs[0]
  }, [child])

  // 关联字段（如物品）显示名称而不是编号
  const titles = useRefTitles(
    label ? [label] : [],
    (rows ?? []).map((r) => r.row),
  )

  const withQty = !!a.lines?.quantity
  const tooMuch = (rows ?? []).some((r) => r.qty !== undefined && r.left !== undefined && r.qty > r.left)
  const nothing = !!a.lines && (rows ?? []).every((r) => r.qty !== undefined && r.qty <= 0)

  const submit = async () => {
    if (tooMuch || nothing) return
    setBusy(true)
    setError(undefined)
    try {
      const r = await client.call<{ object?: string; id?: string }>(
        capabilityId(app, from, a.name),
        conversionArgs(id, a.lines ? rows : undefined),
        { idempotencyKey: crypto.randomUUID() },
      )
      onDone(r?.object ?? a.to ?? '', String(r?.id ?? ''))
    } catch (e) {
      const f = classifySubmitError(e, {})
      setError(f.kind === 'validation' ? [f.message, ...f.errors.map((x) => x.message)].join('；') : errorText(t, e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal
      open
      width={a.lines ? 760 : 480}
      title={a.title}
      okText={t('lines.convertSubmit')}
      okButtonProps={{ 'data-action': 'convert-submit', disabled: !rows || tooMuch || nothing, loading: busy }}
      onCancel={onCancel}
      onOk={() => void submit()}
      data-conversion={a.name}
    >
      {a.confirmText && <Typography.Paragraph data-action-confirm-text>{a.confirmText}</Typography.Paragraph>}
      {rec.error ? (
        <Alert type="error" showIcon title={errorText(t, rec.error)} />
      ) : !rows ? (
        <Skeleton active />
      ) : !a.lines ? null : rows.length === 0 ? (
        <Alert type="info" showIcon title={t('lines.convertNoLines')} data-conversion-empty />
      ) : (
        <>
          {withQty && (
            <Typography.Paragraph type="secondary">{t('lines.convertIntro', { target })}</Typography.Paragraph>
          )}
          <Table<ConversionRow>
            size="small"
            rowKey="id"
            pagination={false}
            scroll={{ y: 360 }}
            dataSource={rows}
            columns={[
              {
                key: 'line',
                title: label?.title ?? t('lines.convertLine'),
                render: (_, r, i) => {
                  const v = label ? r.row[label.name] : undefined
                  const text =
                    label?.type === 'ref' && typeof v === 'string'
                      ? (titles?.get(`${label.name}:${v}`) ?? '')
                      : label
                        ? formatValue(label, v, fmt)
                        : ''
                  return text || t('lines.rowNo', { n: i + 1 })
                },
              },
              ...(withQty
                ? [
                    {
                      key: 'total',
                      title: t('lines.convertTotal'),
                      align: 'right' as const,
                      render: (_: unknown, r: ConversionRow) => r.total,
                    },
                    {
                      key: 'done',
                      title: t('lines.convertDone'),
                      align: 'right' as const,
                      render: (_: unknown, r: ConversionRow) => r.done,
                    },
                    {
                      key: 'left',
                      title: t('lines.convertLeft'),
                      align: 'right' as const,
                      render: (_: unknown, r: ConversionRow) => r.left,
                    },
                    {
                      key: 'qty',
                      title: t('lines.convertQty'),
                      width: 160,
                      render: (_: unknown, r: ConversionRow, i: number) => {
                        const over = r.qty !== undefined && r.left !== undefined && r.qty > r.left
                        return (
                          <>
                            <InputNumber<number>
                              aria-label={`${t('lines.rowNo', { n: i + 1 })} ${t('lines.convertQty')}`}
                              data-convert-qty={r.id}
                              min={0}
                              value={r.qty ?? null}
                              status={over ? 'error' : undefined}
                              style={{ width: '100%' }}
                              onChange={(v) =>
                                setRows((cur) => cur?.map((x) => (x.id === r.id ? { ...x, qty: v ?? 0 } : x)))
                              }
                            />
                            {over && (
                              <Typography.Text type="danger" style={{ display: 'block', fontSize: 12 }}>
                                {t('lines.convertQtyTooMuch', { max: r.left })}
                              </Typography.Text>
                            )}
                          </>
                        )
                      },
                    },
                  ]
                : []),
            ]}
          />
          {nothing && rows.length > 0 && (
            <Typography.Text type="warning" style={{ display: 'block', marginTop: 8 }}>
              {t('lines.convertNothing')}
            </Typography.Text>
          )}
        </>
      )}
      {error && <Alert style={{ marginTop: 12 }} type="error" showIcon title={error} data-conversion-error />}
    </Modal>
  )
}
