// The close flow stores a carryover income entry's label as "Doorlopen maand <maand>"
// (backend/internal/httpapi/period_handlers.go, importer/mapper.go). That string is
// stored data and stays as it is, so existing Dutch installs keep their history. The
// UI is bilingual though, so the label is rendered in the language of the interface.
// "Carryover from <month>" is accepted as well (older demo data used it).
const MONTHS_NL = ['januari', 'februari', 'maart', 'april', 'mei', 'juni', 'juli', 'augustus', 'september', 'oktober', 'november', 'december']
const MONTHS_EN = ['january', 'february', 'march', 'april', 'may', 'june', 'july', 'august', 'september', 'october', 'november', 'december']

const LABEL = /^\s*(?:doorlopen maand|carryover from)\s+(.+?)\s*$/i

const capitalise = (s: string) => s.charAt(0).toUpperCase() + s.slice(1)

export function localizeCarryoverLabel(label: string | null | undefined, language: string): string | null | undefined {
  if (!label) return label
  const match = LABEL.exec(label)
  if (!match) return label
  const month = match[1].toLowerCase()
  const index = MONTHS_NL.indexOf(month) >= 0 ? MONTHS_NL.indexOf(month) : MONTHS_EN.indexOf(month)
  if (index < 0) return label
  return language.startsWith('nl')
    ? `Doorlopen maand ${capitalise(MONTHS_NL[index])}`
    : `Carryover from ${capitalise(MONTHS_EN[index])}`
}
