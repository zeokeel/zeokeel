import { describe, expect, it } from 'vitest'
import { isLocationValue, locationFromPosition, mapLink, tooInaccurate } from './geo.ts'

describe('定位值（ADR-098）', () => {
  const pos = { coords: { latitude: 31.2304, longitude: 121.4737, accuracy: 15 }, timestamp: Date.UTC(2026, 11, 12, 1) }
  it('locationFromPosition：{lat, lng, accuracy, at, source: gps}', () => {
    expect(locationFromPosition(pos)).toEqual({
      lat: 31.2304,
      lng: 121.4737,
      accuracy: 15,
      at: '2026-12-12T01:00:00.000Z',
      source: 'gps',
    })
  })
  it('maxAccuracy 超出时需重新定位', () => {
    const v = locationFromPosition(pos)
    expect(tooInaccurate(v, 10)).toBe(true)
    expect(tooInaccurate(v, 15)).toBe(false)
    expect(tooInaccurate(v, undefined)).toBe(false)
  })
  it('isLocationValue', () => {
    expect(isLocationValue(locationFromPosition(pos))).toBe(true)
    expect(isLocationValue({ lat: 1 })).toBe(false)
    expect(isLocationValue(null)).toBe(false)
  })
  it('地图外链：纯链接（OpenStreetMap）', () => {
    expect(mapLink({ lat: 31.2304, lng: 121.4737 })).toBe(
      'https://www.openstreetmap.org/?mlat=31.2304&mlon=121.4737#map=17/31.2304/121.4737',
    )
  })
})
