import { FALLBACK_COORDS, sunTimes, type Coords } from '../sun'
import { isThemeId, type ThemeId } from './themes'

export type ThemeMode = 'fixed' | 'time' | 'sun'
export type ThemePeriod = 'day' | 'evening'

export interface ThemeSettings {
  mode: ThemeMode
  fixed: ThemeId
  day: ThemeId
  night: ThemeId
  dayFrom: string // 'HH:MM'
  nightFrom: string // 'HH:MM'
  useLocation: boolean
  coords: Coords | null
}

export interface ActiveTheme {
  theme: ThemeId
  // null in fixed mode: there is no day/evening distinction then.
  period: ThemePeriod | null
}

export const THEME_STORAGE_KEY = 'theme-settings'

export function defaultThemeSettings(prefersDark: boolean): ThemeSettings {
  return {
    mode: 'fixed',
    fixed: prefersDark ? 'dark' : 'light',
    day: 'light',
    night: 'dark',
    dayFrom: '07:00',
    nightFrom: '20:00',
    useLocation: false,
    coords: null,
  }
}

const TIME_RE = /^([01]\d|2[0-3]):[0-5]\d$/

export function isTimeString(v: unknown): v is string {
  return typeof v === 'string' && TIME_RE.test(v)
}

function toMinutes(hhmm: string): number {
  const [h, m] = hhmm.split(':').map(Number)
  return h * 60 + m
}

function isCoords(v: unknown): v is Coords {
  if (typeof v !== 'object' || v === null) return false
  const c = v as Record<string, unknown>
  return (
    typeof c.lat === 'number' && Number.isFinite(c.lat) && c.lat >= -90 && c.lat <= 90 &&
    typeof c.lon === 'number' && Number.isFinite(c.lon) && c.lon >= -180 && c.lon <= 180
  )
}

// Parses what is in localStorage. Anything unknown or malformed falls back to
// the default for that field, never throws.
export function parseThemeSettings(raw: string | null, prefersDark: boolean): ThemeSettings {
  const d = defaultThemeSettings(prefersDark)
  if (!raw) return d
  let o: unknown
  try {
    o = JSON.parse(raw)
  } catch {
    return d
  }
  if (typeof o !== 'object' || o === null) return d
  const r = o as Record<string, unknown>
  return {
    mode: r.mode === 'fixed' || r.mode === 'time' || r.mode === 'sun' ? r.mode : d.mode,
    fixed: isThemeId(r.fixed) ? r.fixed : d.fixed,
    day: isThemeId(r.day) ? r.day : d.day,
    night: isThemeId(r.night) ? r.night : d.night,
    dayFrom: isTimeString(r.dayFrom) ? r.dayFrom : d.dayFrom,
    nightFrom: isTimeString(r.nightFrom) ? r.nightFrom : d.nightFrom,
    useLocation: typeof r.useLocation === 'boolean' ? r.useLocation : d.useLocation,
    coords: isCoords(r.coords) ? r.coords : d.coords,
  }
}

// True when `now` falls in the day window [dayFrom, nightFrom). The window may
// cross midnight (e.g. day from 20:00 to 06:00). Equal bounds mean always day.
export function isDayByTime(now: Date, dayFrom: string, nightFrom: string): boolean {
  const m = now.getHours() * 60 + now.getMinutes()
  const from = toMinutes(dayFrom)
  const to = toMinutes(nightFrom)
  if (from === to) return true
  return from < to ? m >= from && m < to : m >= from || m < to
}

export function resolveActiveTheme(s: ThemeSettings, now: Date): ActiveTheme {
  if (s.mode === 'fixed') return { theme: s.fixed, period: null }

  let isDay: boolean
  if (s.mode === 'sun') {
    const where = s.useLocation && s.coords ? s.coords : FALLBACK_COORDS
    const sun = sunTimes(now, where)
    // Polar day/night has no sunrise or sunset: use the time window instead.
    isDay = sun
      ? now.getTime() >= sun.sunrise.getTime() && now.getTime() < sun.sunset.getTime()
      : isDayByTime(now, s.dayFrom, s.nightFrom)
  } else {
    isDay = isDayByTime(now, s.dayFrom, s.nightFrom)
  }
  return isDay ? { theme: s.day, period: 'day' } : { theme: s.night, period: 'evening' }
}
