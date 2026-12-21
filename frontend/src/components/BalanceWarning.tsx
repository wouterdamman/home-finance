import { Text } from '@mantine/core'
import { useTranslation } from 'react-i18next'
import { formatCents } from '../lib/money'

interface Props {
  amountCents: number
  // Undefined while the balance is still loading: no warning then.
  balanceCents: number | undefined
}

// Shown under a withdrawal form when the amount is more than the pot or kid
// account holds. It warns and does not block: a correction for an entry that
// was never recorded can legitimately take a balance below zero.
export default function BalanceWarning({ amountCents, balanceCents }: Props) {
  const { t, i18n } = useTranslation()
  if (balanceCents == null || amountCents <= 0 || amountCents <= balanceCents) return null
  const locale = i18n.language.startsWith('nl') ? 'nl-NL' : 'en-US'
  return (
    <Text size="xs" c="orange" role="status">
      {t('pots.exceedsBalance', { balance: formatCents(balanceCents, locale) })}
    </Text>
  )
}
