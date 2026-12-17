import { UploadOutlined } from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import { App, Button, Upload, type UploadFile } from 'antd'
import { useMemo, useRef, useState } from 'react'
import { appendId, mergeOptions, type Option } from './options.ts'
import { type FileTarget, usePickerSource } from './source.tsx'

export interface FileUploadProps {
  target: FileTarget
  value: string | string[] | undefined
  onChange?: (v: string | string[] | undefined) => void
  multiple?: boolean
  /** multifile 的上限（x-zeokeel-file.maxCount，默认 20）。 */
  maxCount?: number
  /** MIME 列表（x-zeokeel-file.accept）。 */
  accept?: readonly string[]
  disabled?: boolean
  initialOptions?: readonly Option[]
  id?: string
}

const EMPTY: readonly Option[] = []

/** 附件、多附件：经 <app>.file.upload 上传（第 13.1.3 节），字段值为文件 ID。 */
export function FileUpload({
  target,
  value,
  onChange,
  multiple,
  maxCount,
  accept,
  disabled,
  initialOptions = EMPTY,
  id,
}: FileUploadProps) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const source = usePickerSource()
  const [names, setNames] = useState<Option[]>(() => [...initialOptions])
  const ids = useMemo(() => (value === undefined ? [] : Array.isArray(value) ? value : [value]), [value])
  // 上传是异步的：完成时按最新值追加（渲染时闭包里的 ids 可能已过时，多个文件并发上传会互相覆盖）
  const latest = useRef(value)
  latest.current = value
  const fileList: UploadFile[] = ids.map((fid) => ({
    uid: fid,
    name: names.find((o) => o.value === fid)?.label ?? fid,
    status: 'done',
  }))
  const limit = multiple ? (maxCount ?? 20) : 1

  return (
    <Upload
      id={id}
      fileList={fileList}
      disabled={disabled}
      accept={accept?.join(',')}
      multiple={multiple}
      showUploadList={{ showRemoveIcon: !disabled }}
      onRemove={(f) => {
        const rest = ids.filter((x) => x !== f.uid)
        onChange?.(multiple ? rest : undefined)
      }}
      customRequest={async ({ file, onSuccess, onError }) => {
        try {
          const r = await source.upload(target, file as File)
          setNames((n) => mergeOptions(n, [{ value: r.id, label: r.name }]))
          const next = multiple ? appendId(latest.current, r.id) : r.id
          latest.current = next
          onChange?.(next)
          onSuccess?.(r)
        } catch (e) {
          void message.error(t('ui.uploadFailed'))
          onError?.(e instanceof Error ? e : new Error(String(e)))
        }
      }}
    >
      {!disabled && ids.length < limit && (
        <Button data-action="upload" icon={<UploadOutlined />}>
          {t('ui.upload')}
        </Button>
      )}
    </Upload>
  )
}
