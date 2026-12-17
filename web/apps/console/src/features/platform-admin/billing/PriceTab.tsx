import { useTranslation } from '@zeokeel/i18n'
import { EmptyState, ErrorState, formatMoney, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Button, Card, Skeleton, Table, Typography } from 'antd'
import { useDateTime } from '../../../shared/datetime.ts'
import type { BillingPrice } from '../billingLogic.ts'

/** 价目页签：模型单价列表（平台管理员可新增/改价，审计员只读）。 */
export function PriceTab({
  platformAdmin,
  auditor,
  priceForbidden,
  pricesPending,
  pricesError,
  prices,
  onRetry,
  onNew,
  onEdit,
}: {
  platformAdmin: boolean
  auditor: boolean
  priceForbidden: boolean
  pricesPending: boolean
  pricesError?: unknown
  prices: readonly BillingPrice[] | undefined
  onRetry: () => void
  onNew: () => void
  onEdit: (p: BillingPrice) => void
}) {
  const { t } = useTranslation()
  const dt = useDateTime()
  return (
    <Card
      data-zk="billing-prices"
      title={t('billing.prices.title')}
      extra={
        platformAdmin ? (
          <Button data-action="price-new" onClick={onNew}>
            {t('billing.prices.new')}
          </Button>
        ) : undefined
      }
    >
      {!platformAdmin && (!auditor || priceForbidden) ? (
        <Alert type="info" showIcon data-zk="billing-prices-forbidden" title={t('billing.prices.forbidden')} />
      ) : (
        <>
          <Typography.Paragraph type="secondary" style={{ marginTop: 0, fontSize: tokens.font.size.xs }}>
            {t('billing.prices.subtitle')}
          </Typography.Paragraph>
          {pricesPending ? (
            <Skeleton active paragraph={{ rows: 3 }} />
          ) : pricesError !== undefined ? (
            <ErrorState error={pricesError} onRetry={onRetry} />
          ) : (prices?.length ?? 0) === 0 ? (
            <EmptyState
              size="inline"
              illustration="inbox"
              title={t('billing.prices.emptyTitle')}
              description={t('billing.prices.emptyHint')}
            />
          ) : (
            <Table<BillingPrice>
              rowKey={(p) => `${p.modelId}:${p.effectiveFrom}`}
              dataSource={prices ?? []}
              pagination={false}
              scroll={{ x: 900 }}
              columns={[
                {
                  title: t('billing.prices.col.model'),
                  key: 'model',
                  render: (_: unknown, p) => (
                    <span style={{ fontFamily: tokens.font.familyMono, fontSize: tokens.font.size.xs }}>
                      {p.modelId}
                    </span>
                  ),
                },
                ...(['inputPerMtok', 'outputPerMtok'] as const).map((k) => ({
                  title: t(`billing.prices.col.${k === 'inputPerMtok' ? 'input' : 'output'}`),
                  key: k,
                  align: 'right' as const,
                  render: (_: unknown, p: BillingPrice) => (
                    <span className="zk-tabular">{formatMoney(p[k], p.currency, { unitPrice: true })}</span>
                  ),
                })),
                {
                  title: t('billing.prices.col.cache'),
                  key: 'cache',
                  align: 'right',
                  render: (_: unknown, p) =>
                    p.cacheReadPerMtok === null || p.cacheReadPerMtok === undefined ? (
                      <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
                        {t('billing.prices.cacheByInput')}
                      </Typography.Text>
                    ) : (
                      <span className="zk-tabular">
                        {formatMoney(p.cacheReadPerMtok, p.currency, { unitPrice: true })}
                      </span>
                    ),
                },
                {
                  title: t('billing.prices.col.effectiveFrom'),
                  key: 'from',
                  render: (_: unknown, p) => dt(p.effectiveFrom),
                },
                {
                  title: t('billing.prices.col.status'),
                  key: 'status',
                  render: (_: unknown, p) =>
                    p.effectiveTo ? (
                      <StatusTag tone="neutral">{t('billing.prices.status.ended')}</StatusTag>
                    ) : (
                      <StatusTag tone="success">{t('billing.prices.status.active')}</StatusTag>
                    ),
                },
                {
                  title: t('billing.prices.col.actions'),
                  key: 'actions',
                  width: 90,
                  render: (_: unknown, p) =>
                    platformAdmin && !p.effectiveTo ? (
                      <Button
                        type="link"
                        data-action="price-edit"
                        onClick={() => onEdit(p)}
                        style={{ paddingInline: 0 }}
                      >
                        {t('billing.prices.edit')}
                      </Button>
                    ) : null,
                },
              ]}
            />
          )}
        </>
      )}
    </Card>
  )
}
