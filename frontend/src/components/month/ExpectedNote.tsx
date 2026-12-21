import { Text } from '@mantine/core'
import type { TextProps } from '@mantine/core'
import { useTranslation } from 'react-i18next'
import { formatCents } from '../../lib/money'

// Expected rows are shown but not counted until they are paid or received.
// This is the dimmed "+ €40.00 expected" under an amount that leaves them out;
// it renders nothing when there is nothing expected.
export default function ExpectedNote({ cents, ...props }: { cents: number | undefined } & TextProps) {
  const { t, i18n } = useTranslation()
  if (!cents) return null
  const locale = i18n.language.startsWith('nl') ? 'nl-NL' : 'en-US'
  return (
    <Text size="xs" c="dimmed" {...props}>
      {t('month.expectedNote', { amount: formatCents(cents, locale) })}
    </Text>
  )
}
