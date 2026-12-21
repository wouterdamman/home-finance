import type { CategoryTotalsCategory } from '../api/types'

// /api/trends/category-totals buckets label-only budget lines (category_id
// NULL — a line with no category, just a label) under a synthetic category
// with id 0, same convention as incomeSourceLabel's carryover bucket. The
// backend sends an English placeholder name for it; the UI is translated,
// so resolve the label here instead of rendering whatever the API happened
// to say.
export const UNCATEGORIZED_CATEGORY_ID = 0

// The savings categories are hidden system categories; the endpoint reports
// their lines together under this synthetic id.
export const SAVINGS_CATEGORY_ID = -1

export function categoryLabel(
  category: Pick<CategoryTotalsCategory, 'id' | 'name'>,
  t: (key: string) => string,
): string {
  if (category.id === UNCATEGORIZED_CATEGORY_ID) return t('trends.uncategorizedCategory')
  if (category.id === SAVINGS_CATEGORY_ID) return t('trends.savingsCategory')
  return category.name
}
