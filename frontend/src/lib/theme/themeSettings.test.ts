import { describe, expect, it } from 'vitest'
import { defaultThemeSettings, isDayByTime, parseThemeSettings, resolveActiveTheme, type ThemeSettings } from './themeSettings'

const at = (h: number, m = 0) => new Date(2026, 5, 21, h, m)
const base: ThemeSettings = { ...defaultThemeSettings(false), day: 'pastel', night: 'grey' }

describe('defaults', () => {
  it('follows prefers-color-scheme for the fixed theme and never flips unasked', () => {
    expect(defaultThemeSettings(true)).toMatchObject({ mode: 'fixed', fixed: 'dark', day: 'light', night: 'dark', dayFrom: '07:00', nightFrom: '20:00', useLocation: false, coords: null })
    expect(defaultThemeSettings(false).fixed).toBe('light')
  })
  it('uses defaults for nothing stored and corrupt storage', () => {
    expect(parseThemeSettings(null, true)).toEqual(defaultThemeSettings(true))
    expect(parseThemeSettings('{nope', true)).toEqual(defaultThemeSettings(true))
    expect(parseThemeSettings('42', false)).toEqual(defaultThemeSettings(false))
  })
  it('replaces invalid fields individually', () => {
    const s = parseThemeSettings(
      JSON.stringify({ mode: 'sun', fixed: 'neon', day: 'pastel', night: 7, dayFrom: '7am', nightFrom: '21:30', useLocation: 'yes', coords: { lat: 99, lon: 5 } }),
      false,
    )
    expect(s).toMatchObject({ mode: 'sun', fixed: 'light', day: 'pastel', night: 'dark', dayFrom: '07:00', nightFrom: '21:30', useLocation: false, coords: null })
  })
  it('keeps valid coords', () => {
    expect(parseThemeSettings(JSON.stringify({ coords: { lat: 52.09, lon: 5.12 } }), false).coords).toEqual({ lat: 52.09, lon: 5.12 })
  })
})

describe('isDayByTime', () => {
  it('handles a normal window', () => {
    expect(isDayByTime(at(6, 59), '07:00', '20:00')).toBe(false)
    expect(isDayByTime(at(7), '07:00', '20:00')).toBe(true)
    expect(isDayByTime(at(19, 59), '07:00', '20:00')).toBe(true)
    expect(isDayByTime(at(20), '07:00', '20:00')).toBe(false)
  })
  it('handles a window crossing midnight', () => {
    expect(isDayByTime(at(23), '20:00', '06:00')).toBe(true)
    expect(isDayByTime(at(3), '20:00', '06:00')).toBe(true)
    expect(isDayByTime(at(12), '20:00', '06:00')).toBe(false)
  })
  it('treats equal bounds as always day', () => {
    expect(isDayByTime(at(3), '08:00', '08:00')).toBe(true)
  })
})

describe('resolveActiveTheme', () => {
  it('fixed ignores the clock and has no period', () => {
    expect(resolveActiveTheme({ ...base, mode: 'fixed', fixed: 'grey' }, at(12))).toEqual({ theme: 'grey', period: null })
  })
  it('time mode picks day or evening theme', () => {
    const s = { ...base, mode: 'time' as const }
    expect(resolveActiveTheme(s, at(12))).toEqual({ theme: 'pastel', period: 'day' })
    expect(resolveActiveTheme(s, at(22))).toEqual({ theme: 'grey', period: 'evening' })
  })
  it('sun mode uses sunrise and sunset of the fallback location (Dutch June: light until ~22:00)', () => {
    const s = { ...base, mode: 'sun' as const }
    expect(resolveActiveTheme(s, at(4))).toMatchObject({ period: 'evening' })
    expect(resolveActiveTheme(s, at(12))).toMatchObject({ period: 'day' })
    expect(resolveActiveTheme(s, at(21))).toMatchObject({ period: 'day' }) // 21:00 is still day in June
    expect(resolveActiveTheme(s, at(23))).toMatchObject({ period: 'evening' })
  })
  it('sun mode uses stored coords only when useLocation is on', () => {
    const arctic = { lat: 78, lon: 15 }
    const off = { ...base, mode: 'sun' as const, coords: arctic, useLocation: false }
    expect(resolveActiveTheme(off, at(12)).period).toBe('day')
    // Polar day: no sunrise/sunset, falls back to the time window (07:00-20:00).
    const on = { ...off, useLocation: true }
    expect(resolveActiveTheme(on, at(12)).period).toBe('day')
    expect(resolveActiveTheme(on, at(22)).period).toBe('evening')
  })
})
