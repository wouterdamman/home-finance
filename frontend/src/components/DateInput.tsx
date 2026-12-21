import { DateInput as MantineDateInput, type DateInputProps } from '@mantine/dates'

// parseTypedDate reads a date the way it is shown: day first (21-12-2026, also
// with / or . and without leading zeros), or ISO (2026-12-21). Mantine's
// default parser only understands ISO, so a typed Dutch date came out as
// nonsense (21-12-2026 became 01-02-2001). Returns YYYY-MM-DD, or null for
// anything that is not a real calendar date.
export function parseTypedDate(value: string): string | null {
  const s = value.trim()
  let d: number, m: number, y: number
  let match = /^(\d{1,2})[-/.](\d{1,2})[-/.](\d{4})$/.exec(s)
  if (match) {
    d = Number(match[1]); m = Number(match[2]); y = Number(match[3])
  } else if ((match = /^(\d{4})-(\d{1,2})-(\d{1,2})$/.exec(s))) {
    y = Number(match[1]); m = Number(match[2]); d = Number(match[3])
  } else {
    return null
  }
  const date = new Date(Date.UTC(y, m - 1, d))
  if (date.getUTCFullYear() !== y || date.getUTCMonth() !== m - 1 || date.getUTCDate() !== d) return null
  return `${String(y).padStart(4, '0')}-${String(m).padStart(2, '0')}-${String(d).padStart(2, '0')}`
}

// DateInput is Mantine's DateInput with the app's display format and a parser
// that matches it. Use it for every typed date field.
export default function DateInput(props: DateInputProps) {
  return <MantineDateInput valueFormat="DD-MM-YYYY" dateParser={parseTypedDate} {...props} />
}
