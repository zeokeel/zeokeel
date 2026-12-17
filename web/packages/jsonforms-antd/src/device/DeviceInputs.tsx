// 桌面端设备控件（ADR-098）：定位（获取当前位置、显示坐标与地图外链）、拍照（选择图片后压缩、加水印再上传）。
// 扫码在桌面端退化为文本输入（controls.tsx 的 scan）。
import { getTimeZone } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import {
  type FileTarget,
  FileUpload,
  type Option,
  type PickerSource,
  PickerSourceProvider,
  usePickerSource,
} from '@zeokeel/ui'
import { App, Button, Space, Typography } from 'antd'
import { useMemo, useState } from 'react'
import { formatLocation, isLocationValue, type LocationValue, locate, mapLink, tooInaccurate } from './geo.ts'
import { compressImage, type WatermarkItem, watermarkLines } from './image.ts'

/** 定位失败的提示键：用户拒绝授权、其他错误（超时、不可用）。 */
export function locateErrorKey(e: unknown): 'device.locateDenied' | 'device.locateFailed' {
  return (e as { code?: unknown } | null)?.code === 1 ? 'device.locateDenied' : 'device.locateFailed'
}

/** LocationView：坐标、精度与 "在地图中打开" 外链（纯链接，不嵌入地图）。 */
export function LocationView({ value }: { value: LocationValue }) {
  const { t } = useTranslation()
  return (
    <Space size="small" wrap data-role="location">
      <Typography.Text>{formatLocation(value)}</Typography.Text>
      <Typography.Link href={mapLink(value)} target="_blank" rel="noopener noreferrer">
        {t('device.openMap')}
      </Typography.Link>
    </Space>
  )
}

export interface LocationInputProps {
  id?: string
  value: unknown
  disabled: boolean
  maxAccuracy?: number
  onChange: (v: LocationValue | undefined) => void
}

export function LocationInput({ id, value, disabled, maxAccuracy, onChange }: LocationInputProps) {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const [busy, setBusy] = useState(false)
  const v = isLocationValue(value) ? value : undefined
  const run = async () => {
    setBusy(true)
    try {
      const loc = await locate()
      if (tooInaccurate(loc, maxAccuracy)) {
        void message.warning(t('device.locateInaccurate', { accuracy: Math.round(loc.accuracy), max: maxAccuracy }))
        return
      }
      onChange(loc)
    } catch (e) {
      void message.error(t(locateErrorKey(e)))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Space id={id} direction="vertical" size={4}>
      {v ? <LocationView value={v} /> : <Typography.Text type="secondary">{t('device.noLocation')}</Typography.Text>}
      {!disabled && (
        <Space size="small">
          <Button size="small" data-action="locate" loading={busy} onClick={() => void run()}>
            {v ? t('device.relocate') : t('device.locate')}
          </Button>
          {v && (
            <Button size="small" type="text" onClick={() => onChange(undefined)}>
              {t('device.clear')}
            </Button>
          )}
        </Space>
      )}
    </Space>
  )
}

/** 拍照上传的附加信息：水印项与水印中的用户、时区。 */
export interface CameraOptions {
  watermark?: readonly WatermarkItem[]
  user?: string
  timeZone?: string
}

/** prepareImage：压缩并按需加水印（含定位时先尽力取一次位置，失败则跳过位置）。 */
export async function prepareImage(file: Blob, o: CameraOptions): Promise<Blob> {
  const items = o.watermark ?? []
  let location: LocationValue | undefined
  if (items.includes('location')) location = await locate().catch(() => undefined)
  const lines = watermarkLines(items, {
    at: new Date(),
    timeZone: o.timeZone ?? getTimeZone(),
    ...(o.user ? { user: o.user } : {}),
    ...(location ? { location } : {}),
  })
  return compressImage(file, lines)
}

/** jpegName：压缩后的文件名（扩展名改为 .jpg）。 */
export function jpegName(name: string): string {
  const base = name.replace(/\.[^.]*$/, '')
  return `${base || 'photo'}.jpg`
}

export interface CameraInputProps extends CameraOptions {
  id?: string
  target: FileTarget
  value: string | string[] | undefined
  multiple: boolean
  maxCount?: number
  disabled: boolean
  initialOptions?: readonly Option[]
  onChange: (v: string | string[] | undefined) => void
}

/** CameraInput：只接受图片；上传前在浏览器中压缩（长边 1920、JPEG）并加水印，原图不上传。 */
export function CameraInput(p: CameraInputProps) {
  const outer = usePickerSource()
  const { watermark, user, timeZone } = p
  const source = useMemo<PickerSource>(
    () => ({
      ...outer,
      upload: async (target, file, signal) => {
        const blob = await prepareImage(file, {
          ...(watermark ? { watermark } : {}),
          ...(user ? { user } : {}),
          ...(timeZone ? { timeZone } : {}),
        })
        return outer.upload(target, new File([blob], jpegName(file.name), { type: 'image/jpeg' }), signal)
      },
    }),
    [outer, watermark, user, timeZone],
  )
  return (
    <PickerSourceProvider source={source}>
      <FileUpload
        {...(p.id ? { id: p.id } : {})}
        target={p.target}
        multiple={p.multiple}
        accept={['image/*']}
        {...(p.maxCount !== undefined ? { maxCount: p.maxCount } : {})}
        value={p.value}
        {...(p.initialOptions ? { initialOptions: p.initialOptions } : {})}
        disabled={p.disabled}
        onChange={p.onChange}
      />
    </PickerSourceProvider>
  )
}
