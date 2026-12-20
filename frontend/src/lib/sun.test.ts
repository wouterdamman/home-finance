import { describe, expect, it } from 'vitest'
import { FALLBACK_COORDS, sunTimes } from './sun'

const UTRECHT = { lat: 52.09, lon: 5.12 }

// Minutes since midnight in Europe/Amsterdam, independent of the test machine's zone.
function amsterdamMinutes(d: Date): number {
  const parts = new Intl.DateTimeFormat('en-GB', {
    timeZone: 'Europe/Amsterdam',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  }).formatToParts(d)
  const h = Number(parts.find((p) => p.type === 'hour')!.value) % 24
  const m = Number(parts.find((p) => p.type === 'minute')!.value)
  return h * 60 + m
}

describe('sunTimes', () => {
  it('matches Utrecht on 2026-12-20 within 3 minutes', () => {
    const s = sunTimes(new Date(2026, 11, 20, 12), UTRECHT)!
    expect(Math.abs(amsterdamMinutes(s.sunrise) - (8 * 60 + 47))).toBeLessThanOrEqual(3)
    expect(Math.abs(amsterdamMinutes(s.sunset) - (16 * 60 + 29))).toBeLessThanOrEqual(3)
  })

  it('gives a long June day (sunrise ~05:18, sunset ~22:03 local)', () => {
    const s = sunTimes(new Date(2026, 5, 21, 12), UTRECHT)!
    expect(Math.abs(amsterdamMinutes(s.sunrise) - (5 * 60 + 18))).toBeLessThanOrEqual(3)
    expect(Math.abs(amsterdamMinutes(s.sunset) - (22 * 60 + 3))).toBeLessThanOrEqual(3)
    expect(s.sunset.getTime()).toBeGreaterThan(s.sunrise.getTime())
  })

  it('returns null for polar night and polar day', () => {
    expect(sunTimes(new Date(2026, 11, 20, 12), { lat: 78, lon: 15 })).toBeNull()
    expect(sunTimes(new Date(2026, 5, 21, 12), { lat: 78, lon: 15 })).toBeNull()
  })

  it('works for the fallback location', () => {
    expect(sunTimes(new Date(2026, 2, 20, 12), FALLBACK_COORDS)).not.toBeNull()
  })
})
