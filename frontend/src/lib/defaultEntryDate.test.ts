import { describe, expect, it } from 'vitest'
import dayjs from 'dayjs'
import { defaultEntryDate } from './defaultEntryDate'

describe('defaultEntryDate', () => {
  const today = dayjs('2026-12-21')

  it('uses today in the current calendar month', () => {
    expect(defaultEntryDate(2026, 12, today)).toBe('2026-12-21')
  })

  it('uses today in the next month, across the year boundary too', () => {
    // A period that starts around the 21st is already "January" by now.
    expect(defaultEntryDate(2027, 1, today)).toBe('2026-12-21')
    expect(defaultEntryDate(2026, 4, dayjs('2026-03-25'))).toBe('2026-03-25')
  })

  it('uses the first of the viewed month for an older month', () => {
    expect(defaultEntryDate(2026, 11, today)).toBe('2026-11-01')
    expect(defaultEntryDate(2025, 12, today)).toBe('2025-12-01')
  })

  it('uses the first of the viewed month for a month further ahead', () => {
    expect(defaultEntryDate(2027, 2, today)).toBe('2027-02-01')
  })
})
