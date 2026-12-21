import dayjs from 'dayjs'

// The date a new entry on a month page starts with.
//
// A month here is a budget period, not strictly a calendar month: a household
// paid around the 21st books into "January" from late December on. So today is
// the right default while the viewed month is the current calendar month or
// the next one. For any other month (catching up on an old one, preparing one
// further ahead) today would put the entry, and the savings deposit it may
// book, in the wrong month entirely; the first of the viewed month is used then.
export function defaultEntryDate(year: number, month: number, today: dayjs.Dayjs = dayjs()): string {
  const viewed = dayjs(`${year}-${String(month).padStart(2, '0')}-01`)
  const monthsAhead = viewed.diff(today.startOf('month'), 'month')
  return (monthsAhead === 0 || monthsAhead === 1 ? today : viewed).format('YYYY-MM-DD')
}
