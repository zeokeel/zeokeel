import { Skeleton } from 'antd'
import type { ReactNode } from 'react'
import { ErrorState, type ErrorStateProps } from './EmptyState.tsx'

/** react-query 查询结果中 QueryState 用到的部分（useQuery / useInfiniteQuery 的结果都满足）。 */
export interface QueryLike {
  isPending: boolean
  isError: boolean
  error: unknown
  data?: unknown
  refetch: () => unknown
}

export interface QueryStateProps {
  query: QueryLike
  /** 数据为空（由调用方按数据形状判断）。 */
  isEmpty: boolean
  /** 空状态（EmptyState）。 */
  empty: ReactNode
  /** 加载中的占位（默认骨架屏）。 */
  loading?: ReactNode
  /** 错误态的尺寸：区块内用 inline，整页用 default。 */
  errorSize?: ErrorStateProps['size']
  /** 错误态的另一个去处（如 403 / 404 的 "返回"）。 */
  errorAction?: ReactNode
  children: ReactNode
}

/**
 * 数据外壳（第 12.10.6 节、ADR-130）：加载、错误、空、内容四种状态只显示一种。
 * 出错且没有已加载的数据时只显示错误态（瞬时故障带 "重试"），不再同时显示 "还没有…·新建…" 的空状态；
 * 已有数据时后台刷新失败仍显示原内容。
 */
export function QueryState({ query, isEmpty, empty, loading, errorSize, errorAction, children }: QueryStateProps) {
  if (query.isError && query.data === undefined)
    return (
      <ErrorState
        error={query.error}
        onRetry={() => void query.refetch()}
        {...(errorSize ? { size: errorSize } : {})}
        {...(errorAction ? { action: errorAction } : {})}
      />
    )
  if (query.isPending) return <>{loading ?? <Skeleton active />}</>
  if (isEmpty) return <>{empty}</>
  return <>{children}</>
}

/**
 * queryEmpty：表格 / 列表的空位（antd locale.emptyText）。查询出错时返回错误态（默认区块级，带重试），
 * 否则返回给定的空状态——表格不会在接口报错时显示 "还没有…·新建…"（ADR-130）。
 */
export function queryEmpty(query: QueryLike, empty: ReactNode, size: ErrorStateProps['size'] = 'inline'): ReactNode {
  if (query.isError && query.data === undefined)
    return <ErrorState size={size} error={query.error} onRetry={() => void query.refetch()} />
  return empty
}
