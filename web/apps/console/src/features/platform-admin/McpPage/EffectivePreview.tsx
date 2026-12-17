import { useQuery } from '@tanstack/react-query'
import type { AppItem, FederationServer } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, ErrorState, FormField, tokens } from '@zeokeel/ui'
import { Button, Col, Collapse, Input, Row, Skeleton } from 'antd'
import { useId, useState } from 'react'
import { UserSearchSelect } from '../../../shared/pickers.tsx'
import {
  EFFECTIVE_QUERY_KEY,
  type EffectiveField,
  effectiveInput,
  effectiveQueryKey,
  type McpGrantEffectiveInput,
  type McpRole,
  previewEffective,
  targetChoices,
} from '../mcpGrant.ts'
import { EffectiveResultView } from './EffectiveResultView.tsx'
import { TargetControl } from './parts.tsx'

// ---------- 预览表单与查询 ----------

function EffectivePreview({
  role,
  apps,
  servers,
  knownExtPrefixes,
  manualExt,
}: {
  role: McpRole
  apps: readonly Pick<AppItem, 'key' | 'name' | 'status'>[]
  servers: readonly Pick<FederationServer, 'prefix' | 'title'>[]
  knownExtPrefixes: readonly string[]
  manualExt: boolean
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const admin = role === 'all'
  const [userId, setUserId] = useState<string | undefined>(undefined)
  const [userName, setUserName] = useState<string | undefined>(undefined)
  const [target, setTarget] = useState<string | undefined>(undefined)
  const [manualPrefix, setManualPrefix] = useState('')
  const [clientId, setClientId] = useState('')
  const [errors, setErrors] = useState<EffectiveField[]>([])
  const [submitted, setSubmitted] = useState<McpGrantEffectiveInput | null>(null)
  const userFieldId = useId()
  const targetFieldId = useId()
  const prefixFieldId = useId()
  const clientFieldId = useId()
  const choices = targetChoices({ role, apps, servers, knownExtPrefixes, allowAll: false, manualExt })
  const clearError = (...fields: EffectiveField[]) => setErrors((prev) => prev.filter((f) => !fields.includes(f)))
  const query = useQuery({
    queryKey: submitted ? effectiveQueryKey(submitted) : [EFFECTIVE_QUERY_KEY, '', '', ''],
    enabled: submitted !== null,
    queryFn: ({ signal }) => previewEffective(client, submitted as McpGrantEffectiveInput, { signal }),
  })
  const runPreview = () => {
    const built = effectiveInput({ userId, target, manualPrefix, clientId })
    if (!built.ok) {
      setErrors(built.errors)
      setSubmitted(null)
      return
    }
    setErrors([])
    setSubmitted(built.input)
  }
  const targetError = errors.includes('target')
    ? t('mcp.err.target')
    : errors.includes('manualPrefix')
      ? t('mcp.err.prefix')
      : undefined
  const targetHint = role === 'ext' ? t('mcp.targetExtOnlyHint') : manualExt ? t('mcp.targetManualHint') : undefined
  return (
    <div data-zk="mcp-preview-panel">
      <Row gutter={[tokens.space[3], tokens.space[3]]} align="bottom">
        <Col xs={24} md={12} lg={9}>
          <FormField
            label={t('mcp.preview.user')}
            required
            error={errors.includes('user') ? t('mcp.err.user') : undefined}
            htmlFor={userFieldId}
          >
            <UserSearchSelect
              id={userFieldId}
              aria-label={t('mcp.preview.user')}
              placeholder={t('mcp.preview.userPlaceholder')}
              value={userId ?? null}
              initialLabel={userName}
              onChange={(id, label) => {
                setUserId(id)
                setUserName(label)
                setSubmitted(null)
                clearError('user')
              }}
            />
          </FormField>
        </Col>
        <Col xs={24} md={12} lg={9}>
          <FormField
            label={t('mcp.preview.target')}
            required
            error={targetError}
            hint={targetHint}
            htmlFor={targetFieldId}
          >
            <TargetControl
              id={targetFieldId}
              prefixId={prefixFieldId}
              value={target}
              onChange={(v) => {
                setTarget(v)
                setSubmitted(null)
                clearError('target', 'manualPrefix')
              }}
              manualPrefix={manualPrefix}
              onManualPrefixChange={(v) => {
                setManualPrefix(v)
                setSubmitted(null)
                clearError('manualPrefix')
              }}
              choices={choices}
              apps={apps}
              servers={servers}
              placeholder={admin ? t('mcp.preview.targetPlaceholder') : t('mcp.preview.extTargetPlaceholder')}
            />
          </FormField>
        </Col>
        <Col xs={24} md={24} lg={6}>
          <Button
            data-action="preview-effective"
            loading={query.isFetching}
            onClick={runPreview}
            style={{ width: '100%' }}
          >
            {t('mcp.preview.action')}
          </Button>
        </Col>
      </Row>
      <Collapse
        ghost
        style={{ marginTop: tokens.space[2] }}
        items={[
          {
            key: 'advanced',
            label: t('mcp.preview.advanced'),
            children: (
              <FormField label={t('mcp.preview.clientId')} hint={t('mcp.preview.clientIdHint')} htmlFor={clientFieldId}>
                <Input
                  id={clientFieldId}
                  value={clientId}
                  onChange={(e) => {
                    setClientId(e.target.value)
                    setSubmitted(null)
                  }}
                  autoComplete="off"
                />
              </FormField>
            ),
          },
        ]}
      />
      <div data-zk="mcp-preview-result" style={{ marginTop: tokens.space[4] }}>
        {!submitted ? (
          <EmptyState
            size="inline"
            illustration="search"
            title={t('mcp.preview.emptyTitle')}
            description={t('mcp.preview.emptyHint')}
          />
        ) : query.isPending ? (
          <Skeleton active paragraph={{ rows: 3 }} />
        ) : query.isError ? (
          <ErrorState size="inline" error={query.error} onRetry={() => void query.refetch()} />
        ) : query.data ? (
          <EffectiveResultView result={query.data} userName={userName} apps={apps} servers={servers} />
        ) : null}
      </div>
    </div>
  )
}

export { EffectivePreview }
