import { Badge } from '@mantine/core'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router-dom'
import { monthNames } from '../lib/monthNames'

interface LinkedEntryBadgeProps {
  link: { year: number; month: number; categoryId: number }
  namespace: 'pots' | 'kids'
}

// A ledger entry created by a transaction is owned by that transaction: it is
// read-only here and points back to the month it was booked from.
export default function LinkedEntryBadge({ link, namespace }: LinkedEntryBadgeProps) {
  const { t, i18n } = useTranslation()
  const month = monthNames(i18n.language)[link.month - 1] ?? String(link.month)
  return (
    <Badge
      component={Link}
      to={`/months/${link.year}/${link.month}/transactions?category=${link.categoryId}`}
      variant="light"
      color="blue"
      size="xs"
      style={{ textTransform: 'none' }}
    >
      {t(`${namespace}.linkedEntry`, { month })}
    </Badge>
  )
}
