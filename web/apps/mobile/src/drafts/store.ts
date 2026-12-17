// 移动端本机存储（ADR-098）：IndexedDB 数据库 zeokeel-drafts，两张表：drafts（表单草稿）、queue（离线新建队列）。
// 接口只有 get / put / delete / list，单元测试用内存实现（memoryStore）。

export type StoreName = 'drafts' | 'queue'

/** 存储的值都带主键 key。 */
export interface Keyed {
  key: string
}

export interface LocalStore {
  get<T extends Keyed>(store: StoreName, key: string): Promise<T | undefined>
  put<T extends Keyed>(store: StoreName, value: T): Promise<void>
  delete(store: StoreName, key: string): Promise<void>
  list<T extends Keyed>(store: StoreName): Promise<T[]>
}

export const DB_NAME = 'zeokeel-drafts'
const DB_VERSION = 1

/** 草稿键：user/env/app/object/recordId|new。 */
export function draftKey(k: { user: string; env: string; app: string; object: string; recordId?: string }): string {
  return `${k.user}/${k.env}/${k.app}/${k.object}/${k.recordId ?? 'new'}`
}

/** memoryStore：内存实现（测试，以及浏览器不提供 IndexedDB 时的退路，刷新后丢失）。 */
export function memoryStore(): LocalStore {
  const tables: Record<StoreName, Map<string, unknown>> = { drafts: new Map(), queue: new Map() }
  const copy = <T>(v: T): T => structuredClone(v)
  return {
    async get<T extends Keyed>(store: StoreName, key: string) {
      const v = tables[store].get(key)
      return v === undefined ? undefined : copy(v as T)
    },
    async put(store, value) {
      tables[store].set(value.key, copy(value))
    },
    async delete(store, key) {
      tables[store].delete(key)
    },
    async list<T extends Keyed>(store: StoreName) {
      return [...tables[store].values()].map((v) => copy(v as T))
    },
  }
}

const req = <T>(r: IDBRequest<T>): Promise<T> =>
  new Promise((resolve, reject) => {
    r.onsuccess = () => resolve(r.result)
    r.onerror = () => reject(r.error)
  })

/** idbStore：IndexedDB 实现。 */
export function idbStore(factory: IDBFactory = indexedDB): LocalStore {
  let db: Promise<IDBDatabase> | undefined
  const open = () => {
    db ??= new Promise<IDBDatabase>((resolve, reject) => {
      const r = factory.open(DB_NAME, DB_VERSION)
      r.onupgradeneeded = () => {
        for (const name of ['drafts', 'queue'] as const) {
          if (!r.result.objectStoreNames.contains(name)) r.result.createObjectStore(name, { keyPath: 'key' })
        }
      }
      r.onsuccess = () => resolve(r.result)
      r.onerror = () => reject(r.error)
    })
    return db
  }
  const tx = async (store: StoreName, mode: IDBTransactionMode) =>
    (await open()).transaction(store, mode).objectStore(store)
  return {
    async get<T extends Keyed>(store: StoreName, key: string) {
      return (await req((await tx(store, 'readonly')).get(key))) as T | undefined
    },
    async put(store, value) {
      await req((await tx(store, 'readwrite')).put(value))
    },
    async delete(store, key) {
      await req((await tx(store, 'readwrite')).delete(key))
    },
    async list<T extends Keyed>(store: StoreName) {
      return (await req((await tx(store, 'readonly')).getAll())) as T[]
    },
  }
}

let current: LocalStore | undefined

/** localStore：当前使用的存储（有 IndexedDB 时用它，否则用内存实现）。 */
export function localStore(): LocalStore {
  current ??= typeof indexedDB !== 'undefined' ? idbStore() : memoryStore()
  return current
}
