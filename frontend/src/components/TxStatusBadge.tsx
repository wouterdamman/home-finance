import { Badge } from '@mantine/core'
import { useTranslation } from 'react-i18next'

export type TxStatus = 'expected' | 'paid' | 'received'

export function isExpected(status: TxStatus): boolean {
  return status === 'expected'
}

// Settled rows render nothing so tables stay calm; only pending items get a badge.
export default function TxStatusBadge({ status }: { status: TxStatus }) {
  const { t } = useTranslation()
  if (!isExpected(status)) return null
  return (
    <Badge variant="light" color="yellow" size="sm">{t('tx.status.expected')}</Badge>
  )
}
