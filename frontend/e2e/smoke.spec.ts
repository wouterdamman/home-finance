import { expect, test, type Page } from '@playwright/test'

// Smoke test for the dependency-automerge gate: every main page must load the
// demo dataset without a console error, a failed API call, a crashed route
// (the error boundary) or an empty shell. A Mantine / recharts / react-router
// bump that breaks a page is caught here, where unit tests cannot see it.
//
// Month 3 of the demo year is used because the demo dataset (backend/cmd/seeddemo)
// seeds all twelve periods of 2026, so March always has data.

const YEAR = 2026

const pages: { name: string; path: string }[] = [
  { name: 'year dashboard', path: `/years/${YEAR}` },
  { name: 'trends', path: '/trends' },
  { name: 'month comparison', path: '/trends/months' },
  { name: 'month overview', path: `/months/${YEAR}/3` },
  { name: 'month transactions', path: `/months/${YEAR}/3/transactions` },
  { name: 'month income', path: `/months/${YEAR}/3/income` },
  { name: 'pots', path: '/pots' },
  { name: 'kids savings', path: '/kids' },
  { name: 'settings', path: '/settings' },
]

// Errors worth failing on, collected for the whole page lifetime.
function watch(page: Page) {
  const problems: string[] = []
  page.on('pageerror', (e) => problems.push(`pageerror: ${e.message}`))
  page.on('console', (m) => {
    if (m.type() === 'error') problems.push(`console.error: ${m.text()}`)
  })
  page.on('response', (r) => {
    const url = new URL(r.url())
    if (url.pathname.startsWith('/api/') && r.status() >= 400) {
      problems.push(`${r.status()} ${r.request().method()} ${url.pathname}`)
    }
  })
  return problems
}

async function expectHealthyPage(page: Page, problems: string[]) {
  const main = page.locator('main')
  await expect(main).toBeVisible()
  await page.waitForLoadState('networkidle')
  // The route error boundary renders an ErrorCard.
  await expect(page.getByTestId('error-card')).toHaveCount(0)
  // An empty shell (lazy chunk loaded but nothing rendered) is a failure too.
  await expect.poll(async () => (await main.innerText()).trim().length).toBeGreaterThan(20)
  expect(problems, problems.join('\n')).toEqual([])
}

for (const { name, path } of pages) {
  test(`${name} loads`, async ({ page }) => {
    const problems = watch(page)
    await page.goto(path)
    await expectHealthyPage(page, problems)
  })
}

// Detail pages hang off a list; follow the first link rather than hard-coding
// ids, so the test does not depend on how the demo seeder numbers rows.
for (const { name, list, prefix } of [
  { name: 'pot detail', list: '/pots', prefix: '/pots/' },
  { name: 'kid detail', list: '/kids', prefix: '/kids/' },
]) {
  test(`${name} loads`, async ({ page }) => {
    const problems = watch(page)
    await page.goto(list)
    const link = page.locator(`a[href^="${prefix}"]`).first()
    await expect(link, `no ${prefix} link on ${list}: is the demo data seeded?`).toBeVisible()
    await link.click()
    await expect(page).toHaveURL(new RegExp(`${prefix}\\d+`))
    await expectHealthyPage(page, problems)
  })
}

// Unknown routes must show the NotFound page (an ErrorCard with a way back to
// the dashboard), not a blank screen. This is the one page where the card is
// expected.
test('unknown route shows not-found', async ({ page }) => {
  await page.goto('/this-route-does-not-exist')
  const card = page.getByTestId('error-card')
  await expect(card).toBeVisible()
  await expect(card.locator('a[href="/"]')).toBeVisible()
})

// Layout regressions on mobile show up as horizontal overflow before anything
// else (a table squeezing a badge, an unwrapped date column).
test('no horizontal overflow', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'mobile layout only')
  for (const { path } of pages) {
    await page.goto(path)
    await page.waitForLoadState('networkidle')
    const overflow = await page.evaluate(
      () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
    )
    expect(overflow, `${path} overflows horizontally by ${overflow}px`).toBeLessThanOrEqual(1)
  }
})
