// 定位（x-zeokeel-ui.widget: location，ADR-098）：浏览器 geolocation 封装。值存入 json 字段。

/** 定位字段的值。 */
export interface LocationValue {
  lat: number
  lng: number
  /** 定位误差（米）。 */
  accuracy: number
  /** 定位时间（ISO 8601）。 */
  at: string
  source: 'gps'
}

interface PositionLike {
  coords: { latitude: number; longitude: number; accuracy: number }
  timestamp: number
}

export function locationFromPosition(p: PositionLike): LocationValue {
  return {
    lat: p.coords.latitude,
    lng: p.coords.longitude,
    accuracy: p.coords.accuracy,
    at: new Date(p.timestamp).toISOString(),
    source: 'gps',
  }
}

/** tooInaccurate：误差超过 maxAccuracy（米）时需要重新定位；未设置上限时总是可接受。 */
export function tooInaccurate(v: Pick<LocationValue, 'accuracy'>, maxAccuracy: number | undefined): boolean {
  return maxAccuracy !== undefined && v.accuracy > maxAccuracy
}

export function isLocationValue(v: unknown): v is LocationValue {
  if (v === null || typeof v !== 'object') return false
  const o = v as Record<string, unknown>
  return typeof o.lat === 'number' && typeof o.lng === 'number' && typeof o.accuracy === 'number'
}

/** mapLink：在地图中打开的外链（纯链接，不嵌入地图）。 */
export function mapLink(v: Pick<LocationValue, 'lat' | 'lng'>): string {
  return `https://www.openstreetmap.org/?mlat=${v.lat}&mlon=${v.lng}#map=17/${v.lat}/${v.lng}`
}

/** formatLocation：坐标与精度的显示文本，如 "31.23042, 121.47370 ±12m"。 */
export function formatLocation(v: Pick<LocationValue, 'lat' | 'lng' | 'accuracy'>): string {
  return `${v.lat.toFixed(5)}, ${v.lng.toFixed(5)} ±${Math.round(v.accuracy)}m`
}

/** geolocationAvailable：浏览器是否提供定位接口。 */
export function geolocationAvailable(): boolean {
  return typeof navigator !== 'undefined' && !!navigator.geolocation
}

/** locate：取一次高精度定位；超时 15 秒。失败时以浏览器错误拒绝（code 1 为用户拒绝授权）。 */
export function locate(): Promise<LocationValue> {
  return new Promise((resolve, reject) => {
    if (!geolocationAvailable()) {
      reject(new Error('geolocation unavailable'))
      return
    }
    navigator.geolocation.getCurrentPosition((p) => resolve(locationFromPosition(p)), reject, {
      enableHighAccuracy: true,
      timeout: 15000,
      maximumAge: 0,
    })
  })
}
