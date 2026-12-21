import { Button, NumberInput } from '@mantine/core'
import DateInput from './DateInput'
import { useTranslation } from 'react-i18next'
import { parseToCents } from '../lib/money'

interface Props {
  dateLabel: string
  submitLabel: string
  date: string | null
  onDateChange: (value: string | null) => void
  amount: number | string
  onAmountChange: (value: number | string) => void
  loading: boolean
  onSubmit: () => void
}

// The date and amount an expected line item is settled with. Settling is the
// moment the real figures are known: the bank's date, and often an amount that
// differs from what was expected. Rendered inside a Modal (desktop) or a
// BottomSheet (mobile) by the page that owns the state.
export default function SettleForm({ dateLabel, submitLabel, date, onDateChange, amount, onAmountChange, loading, onSubmit }: Props) {
  const { t } = useTranslation()
  return (
    <>
      <DateInput label={dateLabel} value={date} onChange={onDateChange} valueFormat="DD-MM-YYYY" />
      <NumberInput
        label={t('common.amount')}
        value={amount}
        onChange={onAmountChange}
        decimalSeparator=","
        decimalScale={2}
        prefix="€ "
        hideControls
      />
      <Button loading={loading} disabled={!parseToCents(String(amount))} onClick={onSubmit}>
        {submitLabel}
      </Button>
    </>
  )
}
