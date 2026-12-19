import { useQuery } from '@tanstack/react-query'
import { isApiErrorCode, type SearchOutput, type SearchResult, snippetParts } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useManifest, useSiteBase } from '@zeokeel/renderer'
import { EmptyState, errorText, tokens } from '@zeokeel/ui'
import { Alert, Card, Input, List, Select, Space, Tag, Typography } from 'antd'
import { Link, useParams, useSearchParams } from 'react-router'

const enc = encodeURIComponent

const capabilityMissing = (e: unknown) => isApiErrorCode(e, 'not_found')

/** 能力不存在（应用没有声明 search.fields 的对象）时不重试；其他错误重试一次。 */
export function searchRetry(failureCount: number, e: Error): boolean {
  return !capabilityMissing(e) && failureCount < 1
}

/** 需要替换为固定文案的错误（返回 i18n 键）；其余错误显示原消息。 */
export function searchErrorKey(e: unknown): string | undefined {
  return capabilityMissing(e) ? 'search.notEnabled' : undefined
}

/** 检索结果视图：摘要按纯文本显示，命中词加粗。 */
export function SearchResults({
  app,
  results,
  objectTitle,
}: {
  app: string
  results: SearchResult[]
  objectTitle: (o: string) => string
}) {
  const { t } = useTranslation()
  const base = useSiteBase(app)
  if (results.length === 0) return <EmptyState illustration="search" title={t('search.empty')} />
  return (
    <List
      dataSource={results}
      renderItem={(r) => (
        <List.Item key={`${r.object}/${r.id}`}>
          <List.Item.Meta
            title={
              <Space>
                <Tag>{objectTitle(r.object)}</Tag>
                <Link to={`${base}/objects/${enc(r.object)}/${enc(r.id)}`}>{r.title || r.id}</Link>
              </Space>
            }
            description={
              <Typography.Paragraph style={{ margin: 0 }}>
                {snippetParts(r.snippet).map((p, i) => {
                  const k = `${i}:${p.text}`
                  return p.hit ? (
                    <Typography.Text key={k} mark>
                      {p.text}
                    </Typography.Text>
                  ) : (
                    <span key={k}>{p.text}</span>
                  )
                })}
              </Typography.Paragraph>
            }
          />
        </List.Item>
      )}
    />
  )
}

/** /apps/:app/search?q=&objects=：全文检索（<app>.search，P1，第 13.2.3 节）。 */
export function SearchPage() {
  const { app = '' } = useParams()
  const { t } = useTranslation()
  const client = useApiClient()
  const manifest = useManifest(app)
  const [params, setParams] = useSearchParams()
  const query = params.get('q') ?? ''
  const objects = params.getAll('object')
  const q = useQuery({
    queryKey: [app, 'search', query, objects],
    enabled: query.trim().length > 0,
    retry: searchRetry,
    queryFn: ({ signal }) =>
      client.call<SearchOutput>(
        `${app}.search`,
        { query: query.trim(), limit: 50, ...(objects.length ? { objects } : {}) },
        { signal },
      ),
  })
  const objs = manifest.data?.objects ?? {}
  const update = (nextQ: string, nextObjects: string[]) => {
    const p = new URLSearchParams()
    if (nextQ) p.set('q', nextQ)
    for (const o of nextObjects) p.append('object', o)
    setParams(p)
  }
  return (
    <Card title={t('search.title')}>
      <Space.Compact style={{ width: '100%', marginBottom: tokens.space[4] }}>
        <Select
          mode="multiple"
          aria-label={t('search.objects')}
          placeholder={t('search.allObjects')}
          style={{ minWidth: 200 }}
          value={objects}
          onChange={(v) => update(query, v)}
          options={Object.entries(objs).map(([k, o]) => ({ value: k, label: o.title ?? k }))}
        />
        <Input.Search
          aria-label={t('search.title')}
          placeholder={t('search.placeholder')}
          defaultValue={query}
          enterButton
          allowClear
          loading={q.isFetching}
          onSearch={(v) => update(v.trim(), objects)}
        />
      </Space.Compact>
      {q.error &&
        (searchErrorKey(q.error) ? (
          <Alert type="info" showIcon title={t(searchErrorKey(q.error) ?? '')} />
        ) : (
          <Alert type="error" showIcon title={errorText(t, q.error)} />
        ))}
      {!query.trim() ? (
        <Typography.Text type="secondary">{t('search.hint')}</Typography.Text>
      ) : q.data ? (
        <SearchResults app={app} results={q.data.results} objectTitle={(o) => objs[o]?.title ?? o} />
      ) : null}
    </Card>
  )
}
