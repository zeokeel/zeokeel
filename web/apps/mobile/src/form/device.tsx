// 移动端设备控件（ADR-098）：扫码、定位、拍照。浏览器原生 API：BarcodeDetector、geolocation、<input capture>。
import { useTranslation } from '@zeokeel/i18n'
import {
  barcodeSupport,
  detectBarcode,
  formatLocation,
  isLocationValue,
  locate,
  locateErrorKey,
  mapLink,
  prepareImage,
  tooInaccurate,
  type WatermarkItem,
} from '@zeokeel/jsonforms-antd'
import type { FieldMeta } from '@zeokeel/renderer'
import { mergeOptions, type Option, type RecordTarget, tokens, usePickerSource } from '@zeokeel/ui'
import { Button, Input, Popup, Toast } from 'antd-mobile'
import { createContext, type ReactNode, useContext, useEffect, useRef, useState } from 'react'
import { isNetworkError } from '../drafts/queue.ts'
import { idsOf } from './model.ts'

/** 表单级的设备上下文：水印中的用户与时区、离线照片暂存、扫码匹配关联记录。 */
export interface DeviceContextValue {
  user?: string
  timeZone?: string
  /** 离线（或上传时断网）拍的照片暂存在本机，返回字段中的占位 ID；未提供时直接报上传失败。 */
  keepLocal?: (field: string, name: string, blob: Blob) => string
  /** 本机暂存照片的占位 ID。 */
  isLocal?: (id: string) => boolean
  /** 按扫到的值匹配关联记录。 */
  matchRecord?: (target: RecordTarget, code: string) => Promise<Option | undefined>
}

const DeviceContext = createContext<DeviceContextValue>({})
export const DeviceProvider = DeviceContext.Provider
export const useDevice = () => useContext(DeviceContext)

type Ui = { widget?: string; location?: { maxAccuracy?: number }; watermark?: WatermarkItem[] }
const uiOf = (meta: FieldMeta): Ui => (meta.schema['x-zeokeel-ui'] as Ui | undefined) ?? {}

/** 扫码弹层：摄像头连续识别；摄像头不可用时可拍照识别。识别到第一个结果即返回。 */
function Scanner({ open, onClose, onCode }: { open: boolean; onClose: () => void; onCode: (code: string) => void }) {
  const { t } = useTranslation()
  const video = useRef<HTMLVideoElement>(null)
  const [noCamera, setNoCamera] = useState(false)
  useEffect(() => {
    if (!open) return
    let stream: MediaStream | undefined
    let timer: ReturnType<typeof setTimeout> | undefined
    let stopped = false
    const tick = async () => {
      if (stopped) return
      const v = video.current
      if (v && v.readyState >= 2) {
        const code = await detectBarcode(v).catch(() => undefined)
        if (code && !stopped) {
          onCode(code)
          return
        }
      }
      timer = setTimeout(() => void tick(), 250)
    }
    navigator.mediaDevices
      ?.getUserMedia({ video: { facingMode: 'environment' }, audio: false })
      .then((s) => {
        stream = s
        if (stopped) return
        if (video.current) {
          video.current.srcObject = s
          void video.current.play().catch(() => {})
        }
        void tick()
      })
      .catch(() => setNoCamera(true)) ?? setNoCamera(true)
    return () => {
      stopped = true
      if (timer) clearTimeout(timer)
      for (const tr of stream?.getTracks() ?? []) tr.stop()
    }
  }, [open, onCode])
  return (
    <Popup visible={open} onMaskClick={onClose} bodyStyle={{ padding: tokens.space[3] }} destroyOnClose>
      <div className="m-scanner" data-role="scanner">
        <div className="m-hint">{noCamera ? t('device.cameraDenied') : t('device.scanning')}</div>
        {!noCamera && <video ref={video} className="m-scanner-video" muted playsInline />}
        <div className="m-row">
          {/* 降级：拍照后识别（仍需要 BarcodeDetector） */}
          <label className="m-file-pick">
            {t('device.takePhoto')}
            <input
              type="file"
              accept="image/*"
              capture="environment"
              hidden
              onChange={async (e) => {
                const f = e.currentTarget.files?.[0]
                e.currentTarget.value = ''
                if (!f) return
                const bmp = await createImageBitmap(f).catch(() => undefined)
                const code = bmp ? await detectBarcode(bmp).catch(() => undefined) : undefined
                if (code) onCode(code)
                else Toast.show({ content: t('device.scanFailed') })
              }}
            />
          </label>
          <Button size="small" onClick={onClose}>
            {t('common.cancel')}
          </Button>
        </div>
      </div>
    </Popup>
  )
}

/** useScan：点击 "扫码" 时检测能力；不支持时提示手工输入（iOS 等）。 */
function useScan(onCode: (code: string) => void) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const start = async () => {
    const s = await barcodeSupport()
    if (!s.available) {
      Toast.show({ content: t('device.scanUnsupported') })
      return
    }
    setOpen(true)
  }
  const scanner = (
    <Scanner
      open={open}
      onClose={() => setOpen(false)}
      onCode={(c) => {
        setOpen(false)
        onCode(c)
      }}
    />
  )
  return { start, scanner }
}

export interface DeviceControlProps {
  meta: FieldMeta
  value: unknown
  onChange: (v: unknown) => void
  readOnly: boolean
  object: string
  labels?: readonly Option[]
  id?: string
}

/** 扫码（文本字段）：输入框 + 扫码按钮，扫到的值填入输入框，可手工修改。 */
export function ScanTextControl({ value, onChange, readOnly, id }: DeviceControlProps) {
  const { t } = useTranslation()
  const { start, scanner } = useScan((c) => onChange(c))
  return (
    <div className="m-scan" data-widget="scan">
      <Input
        id={id}
        value={typeof value === 'string' ? value : ''}
        readOnly={readOnly}
        clearable
        onChange={(s) => onChange(s === '' ? undefined : s)}
      />
      {!readOnly && (
        <Button size="small" data-action="scan" onClick={() => void start()}>
          {t('device.scan')}
        </Button>
      )}
      {scanner}
    </div>
  )
}

/** 扫码（关联字段）：选择器 + 扫码按钮；扫到的值按业务编号匹配记录，找不到时提示并保留手工选择。 */
export function ScanRefControl({ meta, onChange, readOnly, picker }: DeviceControlProps & { picker: ReactNode }) {
  const { t } = useTranslation()
  const dev = useDevice()
  const target = (meta.schema['x-zeokeel-ref'] as RecordTarget | undefined) ?? undefined
  const { start, scanner } = useScan(async (code) => {
    const hit = target && dev.matchRecord ? await dev.matchRecord(target, code).catch(() => undefined) : undefined
    if (hit) onChange(hit.value)
    else Toast.show({ content: t('device.scanNotFound', { code }) })
  })
  return (
    <div className="m-scan" data-widget="scan">
      {picker}
      {!readOnly && (
        <Button size="small" data-action="scan" onClick={() => void start()}>
          {t('device.scan')}
        </Button>
      )}
      {scanner}
    </div>
  )
}

/** 定位：显示坐标、精度与地图外链；超出 maxAccuracy 时提示重新定位。 */
export function LocationControl({ meta, value, onChange, readOnly }: DeviceControlProps) {
  const { t } = useTranslation()
  const [busy, setBusy] = useState(false)
  const v = isLocationValue(value) ? value : undefined
  const max = uiOf(meta).location?.maxAccuracy
  const run = async () => {
    setBusy(true)
    try {
      const loc = await locate()
      if (tooInaccurate(loc, max)) {
        Toast.show({ content: t('device.locateInaccurate', { accuracy: Math.round(loc.accuracy), max }) })
        return
      }
      onChange(loc)
    } catch (e) {
      Toast.show({ content: t(locateErrorKey(e)) })
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="m-location" data-widget="location">
      {v ? (
        <div data-role="location">
          <span>{formatLocation(v)}</span>{' '}
          <a href={mapLink(v)} target="_blank" rel="noopener noreferrer">
            {t('device.openMap')}
          </a>
        </div>
      ) : (
        <div className="m-hint">{t('device.noLocation')}</div>
      )}
      {!readOnly && (
        <Button size="small" data-action="locate" loading={busy} onClick={() => void run()}>
          {v ? t('device.relocate') : t('device.locate')}
        </Button>
      )}
    </div>
  )
}

/** 拍照：调用后置摄像头拍照，浏览器中压缩（长边 1920、JPEG 0.82）并加水印后上传；原图不上传。离线时暂存本机。 */
export function CameraControl({ meta, value, onChange, readOnly, labels, object, id }: DeviceControlProps) {
  const { t } = useTranslation()
  const source = usePickerSource()
  const dev = useDevice()
  const multiple = meta.schema.type === 'array'
  const ids = idsOf(value)
  const [names, setNames] = useState<Option[]>(() => [...(labels ?? [])])
  const [busy, setBusy] = useState(false)
  const latest = useRef(value)
  latest.current = value
  const name = (fid: string) => names.find((o) => o.value === fid)?.label ?? fid
  const add = (fid: string, label: string) => {
    setNames((n) => mergeOptions(n, [{ value: fid, label }]))
    const cur = idsOf(latest.current)
    const next = multiple ? [...cur, fid] : fid
    latest.current = next
    onChange(next)
  }
  const wm = uiOf(meta).watermark
  return (
    <div className="m-files" data-widget="camera">
      {ids.map((fid) => (
        <div key={fid} className="m-file" data-local={dev.isLocal?.(fid) ? 'true' : undefined}>
          <span>{name(fid)}</span>
          {!readOnly && (
            <Button
              size="mini"
              fill="none"
              onClick={() => {
                const rest = ids.filter((x) => x !== fid)
                onChange(multiple ? (rest.length ? rest : undefined) : undefined)
              }}
            >
              {t('mobile.clear')}
            </Button>
          )}
        </div>
      ))}
      {!readOnly && (multiple || ids.length === 0) && (
        <label className="m-file-pick">
          {busy ? t('device.processing') : t('device.takePhoto')}
          <input
            id={id}
            type="file"
            accept="image/*"
            capture="environment"
            hidden
            disabled={busy}
            data-action="camera"
            onChange={async (e) => {
              const f = e.currentTarget.files?.[0]
              e.currentTarget.value = ''
              if (!f) return
              setBusy(true)
              try {
                const blob = await prepareImage(f, {
                  ...(wm ? { watermark: wm } : {}),
                  ...(dev.user ? { user: dev.user } : {}),
                  ...(dev.timeZone ? { timeZone: dev.timeZone } : {}),
                })
                const fileName = `${f.name.replace(/\.[^.]*$/, '') || 'photo'}.jpg`
                const local = () => {
                  if (!dev.keepLocal) throw new Error('offline')
                  add(dev.keepLocal(meta.name, fileName, blob), fileName)
                }
                if (!navigator.onLine && dev.keepLocal) {
                  local()
                  return
                }
                try {
                  const r = await source.upload(
                    { object, field: meta.name },
                    new File([blob], fileName, { type: 'image/jpeg' }),
                  )
                  add(r.id, r.name)
                } catch (err) {
                  if (isNetworkError(err) && dev.keepLocal) local()
                  else throw err
                }
              } catch {
                Toast.show({ content: t('ui.uploadFailed') })
              } finally {
                setBusy(false)
              }
            }}
          />
        </label>
      )}
    </div>
  )
}
