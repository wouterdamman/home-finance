// Fails when the service worker's precache manifest has lost the app shell.
//
// A green `npm run build` does not prove the PWA still works: overriding
// glob's minimatch to v11 built without error but cut the precache from 72
// entries to 6 (no index.html, no JS), which would have broken every installed
// PWA. A fixed entry count would fail on legitimate chunk-splitting changes
// (vite and recharts bumps move it), so this checks structure instead: the
// things an installed PWA cannot start without must be present.
import { readFileSync } from 'node:fs'

const swPath = process.argv[2] ?? 'dist/sw.js'
const sw = readFileSync(swPath, 'utf8')
const urls = [...sw.matchAll(/url:"([^"]+)"/g)].map((m) => m[1])

const failures = []
const need = (label, ok) => {
  if (!ok) failures.push(label)
}

need('index.html', urls.includes('index.html'))
need('at least one precached .js chunk', urls.some((u) => u.endsWith('.js')))
need('at least one precached .css file', urls.some((u) => u.endsWith('.css')))
need('web app manifest', urls.some((u) => u.endsWith('.webmanifest')))
// The app is code-split; a handful of entries means the glob stopped matching.
need('at least 20 precached entries', urls.length >= 20)

if (failures.length > 0) {
  console.error(`Precache check failed (${urls.length} entries in ${swPath}). Missing:`)
  for (const f of failures) console.error(`  - ${f}`)
  process.exit(1)
}
console.log(`Precache OK: ${urls.length} entries, app shell present.`)
