import { useQuery } from '@tanstack/react-query'
import { type SearchOutput, snippetParts } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useManifest, useSiteEnv } from '@zeokeel/renderer'
import { EmptyState, errorText, StatusTag, tokens } from '@zeokeel/ui'
import { List, SearchBar } from 'antd-mobile'
import { useNavigate, useParams, useSearchParams } from 'react-router'
import { Loading, Page } from '../layout/Page.tsx'
import { recordPath } from '../paths.ts'
import { searchDisabled } from '../records/search.ts'

/** /a/:app/search?q=：应用内检索（<app>.search，ADR-117）：结果显示对象、标题与命中摘要，点击打开记录。 */
export function SearchPage() {
  const { app = '' } = useParams()
  const { t } = useTranslation()
  const navigate = useNavigate()
  const env = useSiteEnv()
  const client = useApiClient()
  const manifest = useManifest(app)
  const [params, setParams] = useSearchParams()
  const query = (params.get('q') ?? '').trim()
  const q = useQuery({
    queryKey: [app, 'search', query],
    enabled: query.length > 0,
    retry: (n, e) => !searchDisabled(e) && n < 1,
    queryFn: ({ signal }) => client.call<SearchOutput>(`${app}.search`, { query, limit: 50 }, { signal }),
  })
  const objs = manifest.data?.objects ?? {}
  return (
    <Page title={t('recordOps.search.title')}>
      <div className="m-toolbar">
        <SearchBar
          className="m-toolbar-search"
          data-search-input
          placeholder={t('recordOps.search.placeholder')}
          defaultValue={query}
          onSearch={(v) => setParams(v.trim() ? { q: v.trim() } : {}, { replace: true })}
          onClear={() => setParams({}, { replace: true })}
        />
      </div>
      {!query ? (
        <div className="m-pad m-hint">{t('recordOps.search.hint')}</div>
      ) : q.error ? (
        <div className="m-pad m-hint">
          {searchDisabled(q.error) ? t('recordOps.search.notEnabled') : errorText(t, q.error)}
        </div>
      ) : !q.data ? (
        <Loading />
      ) : q.data.results.length === 0 ? (
        <EmptyState size="compact" illustration="search" title={t('recordOps.search.empty')} />
      ) : (
        <List mode="card">
          {q.data.results.map((r) => (
            <List.Item
              key={`${r.object}/${r.id}`}
              data-search-result={r.id}
              onClick={() => navigate(recordPath(app, r.object, r.id, env))}
              description={
                <span>
                  {snippetParts(r.snippet).map((p, i) =>
                    p.hit ? (
                      // biome-ignore lint/suspicious/noArrayIndexKey: 片段顺序固定
                      <mark key={i} className="m-search-hit">
                        {p.text}
                      </mark>
                    ) : (
                      // biome-ignore lint/suspicious/noArrayIndexKey: 片段顺序固定
                      <span key={i}>{p.text}</span>
                    ),
                  )}
                </span>
              }
            >
              <StatusTag tone="neutral" style={{ marginRight: tokens.space[2] }}>
                {objs[r.object]?.title ?? r.object}
              </StatusTag>
              {r.title || r.id}
            </List.Item>
          ))}
        </List>
      )}
    </Page>
  )
}
