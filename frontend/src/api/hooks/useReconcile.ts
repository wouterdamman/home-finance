import { useMutation } from '@tanstack/react-query'
import { api } from '../client'

export interface ReconcileBankRow {
  date: string
  name: string
  description: string
  amountCents: number
  out: boolean
  // own_transfer or card_payment: a row with nothing in the app that is
  // usually fine.
  hint?: string
}

export interface ReconcileAppItem {
  kind: 'transaction' | 'budget_line' | 'income_transaction' | 'income_entry' | 'pot_withdrawal' | 'kid_withdrawal'
  id: number
  date?: string
  description: string
  category: string
  amountCents: number
  out: boolean
}

export interface ReconcileResult {
  from: string
  to: string
  bankRows: number
  outsideMonth: number
  matched: { bank: ReconcileBankRow; app: ReconcileAppItem; dateDiffers: boolean }[]
  bankOnly: ReconcileBankRow[]
  appOnly: ReconcileAppItem[]
}

// A comparison, not a change: nothing is invalidated afterwards.
export function useReconcile(periodId: number | undefined) {
  return useMutation({
    mutationFn: (file: File) => {
      const form = new FormData()
      form.append('file', file)
      return api.postForm<ReconcileResult>(`/api/periods/${periodId}/reconcile`, form)
    },
  })
}
