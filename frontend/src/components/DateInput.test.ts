import { describe, expect, it } from 'vitest'
import { parseTypedDate } from './DateInput'

describe('parseTypedDate', () => {
  it('reads day-first dates as displayed', () => {
    expect(parseTypedDate('21-12-2026')).toBe('2026-12-21')
    expect(parseTypedDate('1-2-2027')).toBe('2027-02-01')
    expect(parseTypedDate('21/12/2026')).toBe('2026-12-21')
    expect(parseTypedDate(' 21.12.2026 ')).toBe('2026-12-21')
  })
  it('reads ISO dates', () => {
    expect(parseTypedDate('2026-12-21')).toBe('2026-12-21')
  })
  it('rejects impossible or partial dates', () => {
    expect(parseTypedDate('31-02-2026')).toBeNull()
    expect(parseTypedDate('21-13-2026')).toBeNull()
    expect(parseTypedDate('21-12')).toBeNull()
    expect(parseTypedDate('abc')).toBeNull()
  })
})
