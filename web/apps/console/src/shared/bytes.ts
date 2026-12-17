import { formatFileSize } from '@zeokeel/ui'

/** 字节数 → 人类可读（1024 进制，compact 风格：300 B / 1.5 KB / 1 MB / 1.5 GB；实现见 @zeokeel/ui formatFileSize）。 */
export function formatBytes(bytes: number): string {
  return formatFileSize(bytes, { style: 'compact' })
}
