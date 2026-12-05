import type { DescriptionPreset } from '../api/hooks/useDescriptionSuggestions'
import type { Destination, TransactionDestination } from '../api/types'
import type { Kid, Pot } from '../api/hooks/useSettings'

interface CategoryDefaults {
  savingsPotId?: number | null
}

export function isUsablePot(pot: Pot): boolean {
  return pot.kind === 'normal' && !pot.archivedAt
}

export function isUsableKid(kid: Kid): boolean {
  return !kid.archivedAt
}

function validateDestination(dest: Destination | null | undefined, pots: Pot[], kids: Kid[]): Destination | null {
  if (!dest) return null
  if ('potId' in dest) {
    const pot = pots.find(p => p.id === dest.potId)
    return pot && isUsablePot(pot) ? { potId: pot.id } : null
  }
  const kid = kids.find(k => k.id === dest.kidId)
  return kid && isUsableKid(kid) ? { kidId: kid.id, owner: dest.owner } : null
}

// Prefill for the add form: a description preset with a live target wins,
// otherwise the category's default savings pot, otherwise no destination.
export function resolveDefaultDestination(
  description: string,
  presets: DescriptionPreset[],
  category: CategoryDefaults | undefined,
  pots: Pot[],
  kids: Kid[],
): Destination | null {
  const needle = description.trim().toLowerCase()
  if (needle) {
    const match = presets.find(p => p.description.trim().toLowerCase() === needle)
    const fromPreset = validateDestination(match?.target, pots, kids)
    if (fromPreset) return fromPreset
  }
  return validateDestination(
    category?.savingsPotId != null ? { potId: category.savingsPotId } : null,
    pots,
    kids,
  )
}

export function toDestination(dest: TransactionDestination | null): Destination | null {
  if (!dest) return null
  return 'potId' in dest ? { potId: dest.potId } : { kidId: dest.kidId, owner: dest.owner }
}

export type DestinationKind = 'none' | 'pot' | 'kid'

export function destinationKind(dest: Destination | null): DestinationKind {
  if (!dest) return 'none'
  return 'potId' in dest ? 'pot' : 'kid'
}
