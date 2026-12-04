import { describe, expect, it } from 'vitest'
import { resolveDefaultDestination } from './transactionDestination'
import type { DescriptionPreset } from '../api/hooks/useDescriptionSuggestions'
import type { Kid, Pot } from '../api/hooks/useSettings'

const pots: Pot[] = [
  { id: 1, name: 'Vakantie', kind: 'normal', sortOrder: 0 },
  { id: 2, name: 'Oud', kind: 'normal', sortOrder: 1, archivedAt: '2026-01-01T00:00:00Z' },
  { id: 3, name: 'Carry', kind: 'carryover', sortOrder: 2 },
]
const kids: Kid[] = [
  { id: 10, name: 'Noor', sortOrder: 0 },
  { id: 11, name: 'Oud kind', sortOrder: 1, archivedAt: '2026-01-01T00:00:00Z' },
]

function preset(description: string, target: DescriptionPreset['target']): DescriptionPreset {
  return { id: Math.floor(Math.random() * 10000), description, sortOrder: 0, target }
}

describe('resolveDefaultDestination', () => {
  it('uses the preset target when the description matches a preset', () => {
    const presets = [preset('Sparen Noor', { kidId: 10, owner: 'ours' })]
    expect(resolveDefaultDestination('Sparen Noor', presets, undefined, pots, kids))
      .toEqual({ kidId: 10, owner: 'ours' })
  })

  it('matches case-insensitively and ignores surrounding whitespace', () => {
    const presets = [preset('Vakantie sparen', { potId: 1 })]
    expect(resolveDefaultDestination('  vakantie SPAREN ', presets, undefined, pots, kids))
      .toEqual({ potId: 1 })
  })

  it('falls back to the category savings pot when no preset matches', () => {
    const presets = [preset('Iets anders', { potId: 1 })]
    expect(resolveDefaultDestination('Boodschappen', presets, { savingsPotId: 1 }, pots, kids))
      .toEqual({ potId: 1 })
  })

  it('falls back to the category pot when the matched preset has no target', () => {
    const presets = [preset('Sparen', null)]
    expect(resolveDefaultDestination('Sparen', presets, { savingsPotId: 1 }, pots, kids))
      .toEqual({ potId: 1 })
  })

  it('skips an archived pot target and uses the category fallback', () => {
    const presets = [preset('Oud', { potId: 2 })]
    expect(resolveDefaultDestination('Oud', presets, { savingsPotId: 1 }, pots, kids))
      .toEqual({ potId: 1 })
  })

  it('skips an archived kid target', () => {
    const presets = [preset('Sparen', { kidId: 11, owner: 'theirs' })]
    expect(resolveDefaultDestination('Sparen', presets, undefined, pots, kids)).toBeNull()
  })

  it('skips a carryover pot as a target', () => {
    const presets = [preset('Carry', { potId: 3 })]
    expect(resolveDefaultDestination('Carry', presets, undefined, pots, kids)).toBeNull()
  })

  it('returns null when nothing matches and the category has no savings pot', () => {
    expect(resolveDefaultDestination('Boodschappen', [], { savingsPotId: null }, pots, kids)).toBeNull()
    expect(resolveDefaultDestination('Boodschappen', [], undefined, pots, kids)).toBeNull()
  })

  it('does not treat an empty description as a preset match', () => {
    const presets = [preset('', { potId: 1 })]
    expect(resolveDefaultDestination('   ', presets, undefined, pots, kids)).toBeNull()
  })
})
