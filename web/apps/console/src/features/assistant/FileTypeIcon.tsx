import {
  CodeOutlined,
  FileExcelOutlined,
  FileImageOutlined,
  FileMarkdownOutlined,
  FileOutlined,
  FilePdfOutlined,
  FilePptOutlined,
  FileTextOutlined,
  FileWordOutlined,
  FileZipOutlined,
} from '@ant-design/icons'
import { fileTypeOf } from '@zeokeel/api-client'
import { cssVar } from '@zeokeel/ui'
import type { CSSProperties } from 'react'

const ICONS = {
  word: { Icon: FileWordOutlined, color: cssVar('color.primary') },
  excel: { Icon: FileExcelOutlined, color: cssVar('color.success') },
  ppt: { Icon: FilePptOutlined, color: cssVar('color.warning') },
  pdf: { Icon: FilePdfOutlined, color: cssVar('color.error') },
  image: { Icon: FileImageOutlined, color: cssVar('color.info') },
  markdown: { Icon: FileMarkdownOutlined, color: undefined },
  code: { Icon: CodeOutlined, color: undefined },
  text: { Icon: FileTextOutlined, color: undefined },
  archive: { Icon: FileZipOutlined, color: undefined },
  other: { Icon: FileOutlined, color: undefined },
} as const

/** 按扩展名显示的文件类型图标（Word / Excel / PPT / PDF 用语义色区分，其他跟随文字色）。 */
export function FileTypeIcon({ name, style }: { name: string; style?: CSSProperties }) {
  const type = fileTypeOf(name)
  const { Icon, color } = ICONS[type]
  return <Icon aria-hidden="true" data-filetype={type} style={{ ...(color ? { color } : {}), ...style }} />
}
