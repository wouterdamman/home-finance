import { describe, expect, it } from 'vitest'
import { localizeCarryoverLabel } from './carryoverLabel'

describe('localizeCarryoverLabel', () => {
  it('renders the stored Dutch label in English', () => {
    expect(localizeCarryoverLabel('Doorlopen maand Maart', 'en')).toBe('Carryover from March')
    expect(localizeCarryoverLabel('Doorlopen maand november', 'en-US')).toBe('Carryover from November')
  })

  it('keeps the Dutch label for a Dutch interface', () => {
    expect(localizeCarryoverLabel('Doorlopen maand Mei', 'nl')).toBe('Doorlopen maand Mei')
    expect(localizeCarryoverLabel('Carryover from May', 'nl-NL')).toBe('Doorlopen maand Mei')
  })

  it('leaves anything else untouched', () => {
    expect(localizeCarryoverLabel('Salary Alex', 'en')).toBe('Salary Alex')
    expect(localizeCarryoverLabel('Doorlopen maand Onbekend', 'en')).toBe('Doorlopen maand Onbekend')
    expect(localizeCarryoverLabel(null, 'en')).toBeNull()
    expect(localizeCarryoverLabel(undefined, 'en')).toBeUndefined()
  })
})
