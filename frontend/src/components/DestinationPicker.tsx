import { useState } from 'react'
import { Badge, Popover, SegmentedControl, Select, Stack, Text } from '@mantine/core'
import { useTranslation } from 'react-i18next'
import type { Destination, TransactionDestination } from '../api/types'
import type { Kid, Pot } from '../api/hooks/useSettings'
import { destinationKind, isUsableKid, isUsablePot, type DestinationKind } from '../lib/transactionDestination'

interface DestinationPickerProps {
  value: Destination | null
  onChange: (value: Destination | null) => void
  pots: Pot[]
  kids: Kid[]
  size?: 'xs' | 'sm'
}

export default function DestinationPicker({ value, onChange, pots, kids, size = 'sm' }: DestinationPickerProps) {
  const { t } = useTranslation()
  // Kind is only derivable from a value; "pot" or "kid" picked before choosing
  // a target has no value yet, so the chosen kind is held locally until then.
  const [pendingKind, setPendingKind] = useState<DestinationKind>('none')
  const kind = value ? destinationKind(value) : pendingKind

  const potId = value && 'potId' in value ? value.potId : null
  const kidId = value && 'kidId' in value ? value.kidId : null
  const owner = value && 'owner' in value ? value.owner : 'ours'

  // An archived target stays selectable only while it is the current value,
  // so an old transaction still shows its pot instead of a blank select.
  const potOptions = pots
    .filter(p => isUsablePot(p) || p.id === potId)
    .map(p => ({ value: String(p.id), label: p.name }))
  const kidOptions = kids
    .filter(k => isUsableKid(k) || k.id === kidId)
    .map(k => ({ value: String(k.id), label: k.name }))

  const selectKind = (next: DestinationKind) => {
    setPendingKind(next)
    if (next === 'none') return onChange(null)
    if (next === 'pot') {
      const first = pots.find(isUsablePot)
      return onChange(first ? { potId: first.id } : null)
    }
    const first = kids.find(isUsableKid)
    return onChange(first ? { kidId: first.id, owner: 'ours' } : null)
  }

  return (
    <Stack gap={6}>
      <SegmentedControl
        size={size}
        value={kind}
        onChange={v => selectKind(v as DestinationKind)}
        data={[
          { value: 'none', label: t('tx.destination.none') },
          { value: 'pot', label: t('tx.destination.pot') },
          { value: 'kid', label: t('tx.destination.kid') },
        ]}
      />
      {kind === 'pot' && (
        <Select
          size={size}
          aria-label={t('tx.destination.label')}
          placeholder={t('tx.destination.label')}
          data={potOptions}
          value={potId != null ? String(potId) : null}
          onChange={v => onChange(v ? { potId: Number(v) } : null)}
        />
      )}
      {kind === 'kid' && (
        <>
          <Select
            size={size}
            aria-label={t('tx.destination.label')}
            placeholder={t('tx.destination.label')}
            data={kidOptions}
            value={kidId != null ? String(kidId) : null}
            onChange={v => onChange(v ? { kidId: Number(v), owner } : null)}
          />
          <SegmentedControl
            size={size}
            disabled={kidId == null}
            value={owner}
            onChange={v => {
              if (kidId != null) onChange({ kidId, owner: v as 'ours' | 'theirs' })
            }}
            data={[
              { value: 'ours', label: t('kids.ours') },
              { value: 'theirs', label: t('kids.theirs') },
            ]}
          />
        </>
      )}
    </Stack>
  )
}

function destinationChipText(value: Destination | null, pots: Pot[], kids: Kid[], t: (key: string) => string): string {
  if (!value) return t('tx.destination.none')
  if ('potId' in value) {
    const pot = pots.find(p => p.id === value.potId)
    return `→ ${pot?.name ?? `#${value.potId}`}`
  }
  const kid = kids.find(k => k.id === value.kidId)
  return `→ ${kid?.name ?? `#${value.kidId}`} (${t(`kids.${value.owner}`)})`
}

// Compact desktop control: a badge that opens the picker in a popover.
export function DestinationChip({ value, onChange, pots, kids, chipWithinPortal = true }: Omit<DestinationPickerProps, 'size'> & { chipWithinPortal?: boolean }) {
  const { t } = useTranslation()
  const [opened, setOpened] = useState(false)
  return (
    <Popover width={320} position="bottom-start" withArrow shadow="md" opened={opened} onChange={setOpened} withinPortal={chipWithinPortal}>
      <Popover.Target>
        <Badge
          component="button"
          type="button"
          variant="light"
          color={value ? 'blue' : 'gray'}
          style={{ cursor: 'pointer', textTransform: 'none' }}
          aria-label={t('tx.destination.label')}
          onClick={() => setOpened(o => !o)}
        >
          {destinationChipText(value, pots, kids, t)}
        </Badge>
      </Popover.Target>
      <Popover.Dropdown>
        <DestinationPicker value={value} onChange={onChange} pots={pots} kids={kids} />
      </Popover.Dropdown>
    </Popover>
  )
}

// Read-only "→ Pot" / "→ Kid (owner)" line for transaction rows.
export function DestinationText({ destination }: { destination: TransactionDestination | null }) {
  const { t } = useTranslation()
  if (!destination) return null
  const label = 'potId' in destination
    ? destination.potName
    : `${destination.kidName} (${t(`kids.${destination.owner}`)})`
  return <Text component="span" size="xs" c="dimmed">→ {label}</Text>
}
