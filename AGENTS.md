# AI Agent Instructions

Instructions for AI coding agents (Claude Code, Copilot, Cursor, etc.) working in this repo.

## Project overview

Family budget tracker replacing an Excel workflow. Go backend + React SPA + PostgreSQL.
See `README.md` for full stack details.

## Key conventions

### Money
- **Always integer cents** (`BIGINT`) — never floats for amounts
- Frontend formats via `Intl.NumberFormat`, backend never formats
- Rounding: largest-remainder algorithm in `backend/internal/domain/` — do not change

### Backend
- Router: `go-chi/chi/v5`
- DB access: raw `pgx/v5` — no ORM, no sqlc for new queries (just write SQL directly)
- Migrations: goose SQL files in `backend/migrations/` — always add a new numbered file, never edit existing ones
- Config: env vars via `caarlos0/env/v11`, all in `backend/internal/config/config.go`
- Auth: BFF pattern — HttpOnly session cookie, never expose tokens to the frontend
- Errors: return `{"error": {"code": "...", "message": "..."}}` JSON, use appropriate HTTP status codes
- Audit log: call `s.auditLog()` after any destructive or state-changing action (close, reopen, delete, pot entries)
- Integrations: routes live under `/api/integrations/v1`, authenticate only with DB-backed bearer tokens (`auth.RequireIntegrationToken`) — never sessions, and never bypassed by `DEV_FAKE_AUTH`. They are read-only, and each dataset gets its own scope in `auth.KnownIntegrationScopes` + `auth.RequireScope`. Responses expose no internal ids

### Frontend
- Mantine v9 components — do not mix with other UI libraries
- TanStack Query v5 for all server state — no local state for fetched data
- All user-visible strings must go through `react-i18next` — add keys to both `en.json` and `nl.json`
- Amounts: always pass/receive cents as integers; format with `MoneyText` component or `lib/money.ts`
- No comments in code unless the WHY is non-obvious
- Theme (light/dark/system) and language controls live in Settings > Preferences, not the header — don't re-add them to `AppShell.tsx`
- Chart color palette (income/expenses/surplus + a 4-slot categorical set) is a per-user choice in Settings > Profile (`useChartPalette()` from `frontend/src/contexts/ChartPaletteContext.tsx`), not Preferences — it sits next to avatar/display-name because it's personal, not app-wide. Never hardcode a Mantine color string (`'teal.6'`, `'red.6'`, ...) directly on a chart `series` — pull from `palette.income`/`palette.expenses`/`palette.surplus`/`palette.categorical[i]` (`frontend/src/lib/chartPalette.ts`) so all three palettes (including the hex-based Okabe-Ito one) render correctly everywhere

### Mobile (below Mantine's `sm` breakpoint, 768px)
- Not a responsive shrink of desktop — a separate mobile IA (bottom tab bar, list rows, bottom
  sheets). Desktop JSX must stay untouched; see `immutable-jingling-treehouse.md` plan for the
  full rationale and rejected "shrink the table" approach.
- Each page forks its render tree with `useMediaQuery('(max-width: 47.99em)')` — a structural
  fork, not `hiddenFrom`/`visibleFrom` (those mount both trees, just hide one with CSS).
- Reuse `frontend/src/components/mobile/{MobileList,BottomSheet,HeroStat}.tsx` instead of
  building new mobile-only table/modal patterns per page.
- `MobileList` rows can take a `swipeAction` (via `react-swipeable-list`) for
  delete/archive — mirrors the desktop trash-icon action, don't add a second delete affordance.
- `BottomSheet` is a thin wrapper around Mantine `Drawer` (`position="bottom"`) — always override
  `styles.content` with `height: 'auto'` + a `maxHeight`; the `size` prop does not accept `'auto'`
  for Drawer and silently renders full-height instead of content-height.

### Git
- Conventional commits: `feat:`, `fix:`, `ci:`, `chore:`, `docs:`, `perf:`
- release-please reads commit messages to generate CHANGELOG and bump version automatically
- Never add `Co-Authored-By: Claude` or AI attribution to commits

## Architecture decisions (do not revisit)

- Two images, two pods. `ghcr.io/wouterdamman/home-finance` is the Go API (`deploy/docker/backend.Dockerfile`, `cmd/server`, plus importer and migrate-avatars). `ghcr.io/wouterdamman/home-finance-web` is the frontend (`deploy/docker/frontend.Dockerfile`): `cmd/web` (`internal/webserver`) serves the built SPA and reverse-proxies `/api/` and `/auth/` (decided on the cleaned path) to `BACKEND_URL`. The API no longer serves the SPA in production (`STATIC_DIR` stays an optional dev convenience). The Service named after the Helm release selects the web pods, so the Gateway's HTTPRoute is unchanged; the API sits behind `<release>-api`, reachable only from the web pods (CiliumNetworkPolicy). A Go web server instead of nginx on purpose: stdlib only, same distroless static nonroot base and `readOnlyRootFilesystem` as the API, and the security headers (CSP etc.) stay defined once in `internal/httpsec` (stdlib-only, enforced by `TestWebBinaryDependsOnStdlibOnly`), shared by both binaries (only Permissions-Policy differs: the web server allows `geolocation=(self)`). Both images share the version number; release-please bumps both `x-release-please-version` lines in `values.yaml`. Known consequence: the API sees the web pod as `RemoteAddr`, so per-IP rate limiting for unauthenticated routes is shared across all clients (the proxy appends the real client to `X-Forwarded-For`, which the API does not trust or read).
- Surplus calculation: `incomeTotalCents - expenseTotalCents + withdrawalsCents` (booked savings withdrawals: pot_ledger and kid_savings_ledger withdrawal rows with `period_id` set; the one shared definition is `domain.BookedWithdrawalsForPeriodSQL` / `BookedWithdrawalsForYearSQL` — never sum pot_ledger alone). Changed deliberately in 2026-12. Transactions sum used when `tracks_transactions=true`.
- Close algorithm: single DB transaction — totals → allocation ledger rows (largest-remainder) → carryover entry in next period → status=closed
- Reopen: delete ledger rows with `source_period_id=N`, delete carryover income entry in N+1, status=open. Blocked if N+1 is already closed.
- Pot `kind='carryover'`: max 1 active (partial unique index). Close writes negative `carryover_out` + income_entry in next period.
- Savings links: a paid expense transaction with a destination (`dest_pot_id`, or `dest_kid_id` + `dest_kid_owner`) owns exactly one deposit in that pot's or kid's ledger (`transaction_id`, `ON DELETE CASCADE`). The transaction is the single source of truth; `ledger.SyncTransactionLedger` is the only code that creates, moves or removes that deposit — call it after any change to a transaction's status, amount, date or destination instead of writing ledger rows directly. Expected transactions have no deposit. Defaults come from `category_description_presets.target_*` and `categories.savings_pot_id`.
- Savings deposits ("Stortingen spaargeld" on the month page) are ordinary transactions in the one category with `categories.is_savings_deposit=true` (chosen in Settings › Savings via `PUT /api/savings-settings`, or created as "Sparen" by the first deposit), with a pot or kid destination. `POST /api/periods/{id}/savings-deposits` (`savings_deposit_handlers.go`) also makes sure the month has a tracking budget line for that category, without it the expense would not count. They count as expenses; there is no separate surplus term. `transactions.repeats` (default true) controls copy-forward: `copyPeriodTemplate` copies only `repeats` rows, and the section books one-offs with `repeats=false`. Deposits to an institution outside the pots (a broker, another bank) go into the one category with `categories.is_external_savings=true`: no destination, the institution name as description, picked from that category's description presets (added and renamed in Settings › Savings). That category is never auto-created; without it the endpoint answers `409 no_external_savings_category`. A category carries at most one of the two flags (`categories_savings_kind_chk`). Export/import does not carry `repeats` or either category flag.
- `pot_ledger.period_id` means three different things by `entry_type`: the closed period (`allocation`), the *next* period (`carryover_out`), and the month a withdrawal is booked into (`withdrawal`, counts toward that month's surplus). `source_period_id` is only for `allocation`/`carryover_out` — reopen deletes every row with `source_period_id=N`, so booked withdrawals and transaction-linked deposits must never set it (migration 0023/0024 CHECKs enforce this). `kid_savings_ledger.period_id` is the same idea for kids, but only ever on `withdrawal` rows (migration 0025 CHECK; a transaction-linked row never has it). Kid withdrawals count toward the surplus like pot withdrawals, because the money goes back to the joint account and is spent there. Manual kid and pot deposits are refused (`400 deposit_via_month`): a kid or pot deposit only exists as a transaction with that destination in its month.
- Pot split percentages must always total 100%. If a carryover pot exists, `handleReplaceSplits` never stores its client-supplied percentage — it's always recomputed server-side as `100 − sum(other pots)` and rejects the save if that would go negative. Without a carryover pot, the submitted total must equal 100% exactly. Do not let a code path treat the carryover pot's percentage as user-editable data; `LargestRemainderSplit` assumes the total is already 100% and will misallocate the surplus onto an arbitrary pot if that invariant is broken upstream.
- `years` is a plain registry table (not derived from `periods`), populated by explicit creation (`POST /api/years`, Settings > Years UI) or automatically when a period is created for a new year. The year-list UI (sidebar) reads from this table, not from a computed range — a year with zero periods can still be "created" and will show up.
- `tracks_transactions=false` on a budget_line: uses `amount_cents` directly (no transaction summing)
- `include_in_template=true` on sources/categories: copied when auto-templating a new period. For an itemized income source or category (`is_itemized=true`) that also has `autofill_actual=true`, this additionally copies its `income_transactions`/`transactions` line items (not just the `income_entries`/`budget_lines` header row) into the new period — `copyPeriodTemplate` (`period_handlers.go`) inserts them with `tx_date` reset to the 1st of the new period's month, same amounts/descriptions as the source period, `status='expected'`, and each row's destination (kept from the source row if still valid, otherwise derived from the matching description preset or the category's `savings_pot_id`). Copied rows never create ledger rows until they are marked paid. Without `autofill_actual`, an itemized source/category always starts a new period with zero transactions regardless of `include_in_template`. A non-template source's transactions never copy either way, even if the source period had them.
- `budget_lines.tracks_transactions` is deliberately editable **per period**, independent of `categories.is_itemized` — this is intentional, not drift to "fix away". Some categories (e.g. a pet-costs line) are a single amount most months but need splitting into several dated transactions in others; the toggle icon in `MonthOverview` (with a confirm dialog, see below) exists for exactly that. `categories.is_itemized` is only the *default* applied when a new period is templated (`handleCreatePeriod`'s copy-from-previous-period INSERT derives `tracks_transactions` fresh from `categories.is_itemized` via a `LEFT JOIN`, not by copying the prior period's value forward) — after creation, the per-period value is the only thing that matters, and a change in Settings never retroactively touches existing periods.
- The `tracks_transactions` toggle (`MonthOverview.tsx`, `handleToggleTracking`) requires confirmation via `modals.openConfirmModal` before mutating — a prior version toggled on a bare click and a stray click during unrelated testing silently flipped two budget lines' state for a whole month, which went unnoticed until the numbers looked wrong weeks later. Don't remove the confirm step to "simplify" the interaction.
- RBAC (migration 0008): `users.role` is `'admin'|'user'`, default `'user'`. `auth.RequireAdmin` (DB lookup per request, not session-cached, so a role change in Settings > Users takes effect immediately without re-login) gates write endpoints for categories/income-sources/pot *definitions*/years, year lock/unlock, period close/reopen/delete, xlsx import, year export, `/api/audit-log`, `/api/docs`, `/api/openapi.yaml`, and `/api/users*`. Read endpoints stay open — a `role=user` account still needs them to use the app. `INITIAL_ADMIN_EMAILS` only sets the role on the INSERT branch of `upsertUserCtx` — an existing user's role is never touched on login, so it can't silently revert an admin's change. The last remaining admin can't be demoted (`handleUpdateUserRole` counts admins first).
- Pot and kid-savings **ledger** writes are deliberately *not* admin-gated: `POST /api/pots/{id}/entries`, `PATCH|DELETE /api/pot-entries/{id}` and their kid equivalents (`POST /api/kids/{id}/entries`, `PATCH|DELETE /api/kid-entries/{id}`) are everyday data entry that `PotDetail.tsx`/`KidSavingsDetail.tsx` put in front of every family member — putting `requireAdmin` on them breaks the feature outright for a `role=user` account. Only the *definitions* are admin-gated (`POST|PUT /api/pots`, `/api/pots/{id}/archive`, `PATCH /api/kids/{id}/reported-balance`). The control that protects these rows is the locked-year check, not the role gate: a ledger row carries its own `entry_date` and has no `period_id`, so `isPeriodWritable` never covered it — `isYearWritable(ctx, pool, w, <entry_date year>)` (`helpers.go`) is what turns a write into a locked year into `409 year_locked`. Any new endpoint that writes rows keyed on a date rather than a period needs the same call. Ledger rows created from a transaction (`transaction_id` set) are not data entry at all: `PATCH|DELETE` on them returns `409 linked_to_transaction`, and they change only through their transaction.
- Backup and restore (`internal/backup`, `GET /api/backup`, `POST /api/restore`) carry every app table as stored, ids included, and re-derive nothing. A restore deletes all app data, inserts the document's rows, resets the id sequences, and compares row counts and pot/kid balances with the summary inside the document before it commits. **A new app table must be added to `tables` in `backup.go`** (parents before children) or to `Excluded`; `TestEveryTableIsBackedUpOrExcluded` fails otherwise. A new column needs nothing: an older backup leaves it at its default. Users, sessions, tokens, dashboards and the audit log are excluded on purpose. The backup tests create and drop their own scratch databases (`CREATE DATABASE` next to `DATABASE_URL`), because a restore replaces everything and the rest of the suite shares one database.
- Excel export (`export_handlers.go`) and import (`internal/importer`) share one sheet format: the app's own export (`YYYY-MM` sheets, readable Income/Expenses/Transactions sections, real per-transaction dates), built for an export→edit→reimport round trip. `importer.DetectAndParse` accepts nothing else; the old Fam_Finance workbook layout and the category aliases that served it were removed (migration 0028). For a complete copy of the data use the backup instead (previous point): the workbook is a per-year editing format and does not carry everything. The export's labels follow the `lang` query parameter (`en` default, `nl`): every string it writes lives in the `exportLabels` table in `export_labels.go`, and the parser (`parser_export_format.go`) must accept both languages' words. Sheet names are `YYYY-MM` in both. The `Doorlopen maand <maand>` carryover label is stored data (prod history is Dutch) and stays Dutch in both; the month overview renders it in the interface language (`frontend/src/lib/carryoverLabel.ts`), and the parser also accepts `Carryover from <month>`. Pot split percentages don't round-trip through the app's own export — it only snapshots current balances, not each period's `pot_splits` — so a reimported period allocates nothing to pots on close (silent no-op, matches existing `mapper.go` behavior for periods with zero splits). Transaction status and destinations (Status/Spaarpot/Kind/Eigenaar columns) and booked pot and kid withdrawals ("Opnames spaargeld" section, Kind/Eigenaar columns for kids) *do* round-trip: the importer recreates linked deposits through `ledger.SyncTransactionLedger`. A sheet without those columns (an export from before them) is refused for any month or year that holds linked transactions, because reimporting it would drop their deposits. `ResetMaster` is a deliberate full wipe and removes linked deposits along with everything else.
- S3 is used by exactly one feature, the optional audit-log exporter (`S3Config`/`internal/s3client.New()`, consumed only by `internal/auditexport`) — it degrades to "disabled" (export goroutine never starts) rather than failing startup when unset. Avatars are **not** in S3: migration 0013 moved them into `users.avatar_data` BYTEA behind the `avatarstorage.Storage` interface (`avatarstorage.NewPostgres`), `cmd/migrate-avatars` exists only to lift the old filesystem-PVC avatars into that column, and `GET /api/users/:id/avatar` streams those bytes through session auth so they're never a public URL. Don't reintroduce an S3 dependency on the avatar path — `handleUploadAvatar` has none and therefore cannot 503 on missing S3, and `deploy/helm/home-finance/values.yaml` documents object storage as audit-export-only.
- Audit-log S3 export (`internal/auditexport`, opt-in via `AUDIT_EXPORT_INTERVAL`) is an in-app goroutine, not a Kubernetes CronJob — cron can't schedule below one minute and the interval is user-configurable down to seconds. Keyset-resumes from `audit_log_export_state` (singleton row, `last_exported_id`), ships newline-delimited JSON, and a failed tick just logs a warning and retries next interval — same best-effort philosophy as `s.auditLog()` itself, an export hiccup must never affect a user-facing request.
- `/trends` is a modular widget dashboard (`frontend/src/lib/trendsDashboard.ts` — `WidgetConfig` union, `frontend/src/pages/Trends.tsx` — grid/drag/resize/edit-mode), layout persisted in `localStorage` only (`trends-dashboard-v1`, no backend table — single/family-user app, same reasoning as the `AppShell` sidebar-pin pattern). Each widget type is **self-contained**: it owns its own year/month/category selection and does not read the page's single global year `Select` — that global filter only feeds `kpi`/`categoryChart` widgets. Don't wire a new widget type to the global filter unless it genuinely can't stand alone; every widget added after the first redesign (`monthCompare`, `allTimeTrend`, `monthAcrossYears`) is self-contained specifically because the global-filter-coupled ones (the removed `yearCompare` widget, the old always-all-years behavior) were the recurring source of "why does this look empty/wrong" bugs.
- Per-category small-multiple widgets (one card per category) are **not** in `defaultWidgets()` — explicitly rejected as dashboard clutter. The default set is 4 KPI tiles + one all-time trend + one multi-category widget (top 4 by spend, in a *single* widget) + one recent-months widget. `categoryChart` (now multi-select, up to 4 categories per widget) stays addable via "Widget toevoegen" for anyone who wants more.
- `/trends/months` (`frontend/src/pages/MonthCompareDetail.tsx`) is a separate drill-down page, not a widget — compares 2-4 arbitrary (year, month) periods side by side with a per-category diff table (sortable, searchable, per-row hide toggle) plus two charts (income/expenses/surplus per period, and a "biggest movers" ranking of categories by `|last − first|`). Reuses `useTrendsCategoryTotals()`/`useYearSummary()` — no dedicated backend endpoint for this page.
- `autofill_actual` and `is_itemized` (on both `categories` and, since migration 0016, `income_sources`) are no longer mutually exclusive — migration 0014 disabled the combination because `autofill_actual` only ever wrote `default_amount_cents`/`amount_cents`, which every effective-amount read path (`domain.EffectiveExpenseCentsSQL`/`EffectiveIncomeCentsSQL`) ignores once `tracks_transactions`/itemized sums transactions instead. `copyPeriodTemplate` now gives `autofill_actual` a real meaning for itemized rows: it gates copying the prior period's `transactions`/`income_transactions` line items forward (see the `include_in_template` bullet above) instead of writing a never-read default amount. The old server-side reject-if-both-true validation in `handleCreateCategory`/`handleUpdateCategory` and the disabled Switches in Settings are gone.
- Curated description-suggestion presets (`category_description_presets`/`income_source_description_presets`, migration 0015) are a separate, explicitly-curated list managed in Settings. The transaction-entry Autocomplete shows **presets only** — this is a deliberate product decision (user rejected auto-derived history suggestions, which accumulate typos/one-offs over time). The backend still serves `GET .../transaction-descriptions` (built from typed history via `GROUP BY description`) but nothing on the frontend calls it — don't wire it back into the Autocomplete's `data` (this was done once by mistake in a large unrelated commit and had to be reverted again).
- home-finance's Postgres runs on the **shared** `cnpg-shared` CNPG cluster (namespace `cnpg-system`), not a dedicated cluster of its own — `postgres.cnpg.enabled` in `deploy/helm/home-finance/values.yaml` is `false` in prod, confirmed via `kubectl get application home-finance -A` / `kubectl get clusters.postgresql.cnpg.io -A`. The chart's `postgres.cnpg.backup.*` values only take effect if the chart provisions its own dedicated cluster (`cnpg.enabled: true`) — they do **not** configure backups for the shared cluster the app actually uses, and don't need to: `cnpg-shared`'s own backup/restore already covers every database on it, home-finance included, with no per-app setup required. Don't assume flipping `postgres.cnpg.enabled` to `true` "just adds backups" — it would provision an entirely separate Postgres cluster instead, which is neither necessary nor wanted here.

## Known gotchas

- Bank reconciliation (`internal/reconcile`, `POST /api/periods/{id}/reconcile`, page `MonthReconcile.tsx`) is read-only: the CSV is parsed in memory and dropped, never stored or logged. It reads ING's Dutch export (current account and credit card); another bank means mapping its column names in `parse.go`. A month is compared over the dates its own bookings cover, not the calendar month, because a household month can run from payday to payday.
- A user is deactivated (`users.deactivated_at`, `PATCH /api/users/{id}/active`), never deleted: `audit_log.user_id` references the row and the audit log is append-only, so the link can be neither removed nor nulled. `auth.Require` checks the row on every request, which is what ends a deactivated user's open sessions, and the OIDC callback refuses a new one. "At least one admin" counts active admins only. A category, by contrast, can be hard-deleted (`DELETE /api/categories/{id}`) as long as nothing refers to it and it has no savings role.
- No real names of people in the repo: not in migrations, tests, seed data, fixtures or docs. Use invented ones (the seeders use Noor, Daan and Sem). The repo is public, and so is every image built from it. Migration `0017_kid_savings.sql` once seeded the household's own kids; that `INSERT` was removed from the file on purpose (the one deliberate exception to "never edit a migration": databases that already ran it keep their rows, a fresh one starts without kids). Kids are master data now, managed under Settings › Kids (`POST/PUT /api/kids`, `POST /api/kids/{id}/archive`), so a fresh database has none until one is added there or a seeder runs.
- `ModalsProvider` (from `@mantine/modals`, mounted in `frontend/src/main.tsx`) must wrap the app for `modals.openConfirmModal()` to render anything — used for close/reopen month and pot-entry delete confirmations. Without it, calls silently no-op with no console error.
- `@mantine/modals` has no `styles.css` of its own (it reuses core `Modal` styling) — never add a `'@mantine/modals/styles.css'` import, it breaks the Vite build. `@mantine/core`, `@mantine/notifications`, `@mantine/charts`, and `@mantine/dates` each do ship one.
- Local dev Postgres volume must mount at `/var/lib/postgresql` (not `.../data`) — required by the postgres:18+ image layout.
- Type-checking the frontend has two traps that stack, and each one on its own reports a false clean. (1) `cd frontend` explicitly before `npx tsc --noEmit` / `npx vitest run` — from the repo root or `backend/` there is no local `node_modules`, so `npx` fetches the unrelated `tsc@2.x` package from npm and "passes" without checking anything. (2) `tsc --noEmit` does not build project references, so `frontend/tsconfig.json`'s `references: [{ "path": "./tsconfig.node.json" }]` is skipped and `vite.config.ts` — the only file that second project covers — is never type-checked at all (same for `npm run build`'s plain `tsc`). Only `tsc -b` covers both projects; use it when touching `vite.config.ts`.
- Mantine `Text` renders a `<p>` by default. Never pass a block-level component (`Progress`, another `Box`/`div`-based component) as its `children` without `component="div"` — a `<p>` containing a `<div>` is invalid HTML and throws a React hydration warning in the console, not a build error, so it's easy to ship unnoticed. This bit `MobileListRow`'s `subtitle` slot (fixed by forcing `component="div"` there).
- `react-swipeable-list` gestures cannot be verified with synthetic `dispatchEvent(MouseEvent(...))` calls in a scripted browser session — the library needs real, continuous pointer movement. A single tool-driven `left_click_drag` works; a JS loop of manual `mousedown`/`mousemove`/`mouseup` does not. Don't conclude swipe is broken from a failed synthetic-event test — retest with an actual drag gesture.
- PWA icon source SVGs live in `frontend/design-assets/`, not `frontend/public/` — anything in `public/` ships verbatim in the Vite build output, so raw source files there would be served as dead weight. Only the rendered PNG/SVG outputs (`pwa-*.png`, `favicon.svg`, etc.) belong in `public/`.
- Mantine layout region config (`AppShell` `header`/`navbar`/`footer` props) accepts a responsive `{ base, sm, ... }` object for `height`, letting a region collapse to 0 on desktop without a separate conditional — used for the mobile-only bottom tab bar footer.
- pgx v5's extended query protocol rejects multiple SQL statements in one `pool.Exec()` call (`cannot insert multiple commands into a prepared statement`) — a semicolon-separated string of statements silently never worked (found in `importer.wipe()`, which nobody had exercised end-to-end until E2's UI made the wipe option reachable). Split into separate `Exec` calls, or better, rely on `ON DELETE CASCADE` where the schema already has it.
- pgx can't scan a `DATE`/`TIMESTAMPTZ` column into `*string` — it silently errors, and if that error is swallowed (e.g. `if row.Scan(...) != nil { continue }`), the row just vanishes with no visible failure. Scan into `*time.Time` and `.Format(...)` it yourself. (Found in `export_handlers.go`'s transaction rows — every export shipped an empty Transacties section for one full session before a round-trip test surfaced it.)
- A Mantine `Select`/`Tabs`/array-of-object-literal list needs its element type annotated at the point of the literal (e.g. `const items: Item[] = [...]`), not just on a variable that later gets `.filter()`/`.map()`'d — TS widens a union-typed `key: 'a'|'b'` field to plain `string` if the object literal itself isn't in a directly-typed position, and the narrowing doesn't survive the chained call.
- `@mantine/charts` y-axis tick labels fall back to the chart's `valueFormatter` (full-precision `formatCents`, e.g. `"€10.000,00"`) unless you pass `yAxisProps.tickFormatter` explicitly — on any chart whose values can reach 4+ digits, that overflows past the card's left border since the axis gets no extra width for it. Always pass `yAxisProps={{ tickFormatter: (v) => formatCentsCompact(...), width: 56, ticks, domain: [0, ticks.at(-1)] }}` (see `lib/chartAxis.ts`'s `niceAxisTicks` for `ticks`) — every chart in `components/trends/` and `YearDashboard.tsx` follows this pattern, don't add a new chart without it.
- Recharts' own x-axis label auto-thinning (when 8-12+ category ticks don't all fit) picks an uneven subset — e.g. dropping just "Nov" while keeping every other month, instead of a clean "every 2nd". Pass an explicit `xAxisProps={{ interval }}` computed from the point count (`Math.ceil(length / 6) - 1`) instead of trusting the default.
- The Trends widget size picker (`SizeGridPicker.tsx`) is a Home-Assistant-style 2D grid: clicking any cell sets **both** width and height from that cell's column/row position, not just the dimension you meant to change — clicking to widen a widget while its height slider is at 3 will silently reset height to whatever row you clicked in. Use the width slider and height slider independently, or double-check "N breed × M hoog" after a grid click.
- A `SimpleGrid` row only equal-heights its cells if `h="100%"` sits on the element that is *directly* the grid item — wrapping it one level deeper (e.g. `<Table.ScrollContainer><Paper h="100%">`) means the outer `ScrollContainer` stays content-sized and the `h="100%"` on `Paper` resolves against that shrunk parent, not the grid row. Put `h="100%"` on the outermost child of the grid cell.
- A period's effective income/expense total (itemized income sources sum `income_transactions`, tracked budget lines sum `transactions`, everything else uses its own `amount_cents`) must always be computed with `domain.EffectiveIncomeCentsSQL`/`domain.EffectiveExpenseCentsSQL` (`backend/internal/domain/period.go`) — never a plain `SUM(amount_cents)`. Found because `handleClosePeriod` had drifted onto the plain-SUM formula (migration 0010 added itemized income after that handler was written), silently writing a wrong surplus into pot allocations for any period with an itemized source; the same stale formula was duplicated in the importer and the Excel export. Every query that totals a period's income or expenses uses these two shared snippets now — if you add a new one, use them instead of re-deriving the CASE.
- `window.localStorage` comes back `undefined` in this repo's jsdom+Node version combo under vitest (a Node 22+ global/jsdom interaction, not app code) — any test touching `localStorage`-backed code needs the in-memory `Storage` polyfill installed in `frontend/src/test-setup.ts`. Don't add a second ad-hoc mock per test file; the polyfill already runs for every test via `setupFiles`.
- scs (`backend/internal/auth/session.go`) stores session data as `map[string]interface{}`, gob-encoded. Any concrete type put into the session beyond gob's built-ins (string/int/bool/...) must be `gob.Register`'d first, or the session `Commit` fails silently from the handler's point of view: scs's `sessionResponseWriter.Write`/`WriteHeader` doesn't check the commit error before writing the handler's own response body, so the client gets a corrupted response — a 500 "Internal Server Error" body immediately followed by the handler's real success output on the same connection, both rendered as text. This broke the entire step-up-reauth flow (`sm.Put(ctx, "reauthAt", time.Now())` stores a `time.Time`) from the day it shipped, undetected because unit tests never round-trip a session through the real Postgres store. `time.Time` is now registered in `session.go`'s `init()` — if a future session key stores any other non-builtin type, register it there too.
- This app is deployed via ArgoCD, which renders Helm charts via `helm template` and applies them through its own sync engine — it has **no install-vs-upgrade concept**, unlike a literal `helm install`/`helm upgrade`. Any `helm.sh/hook` annotation (even `pre-install`-only) becomes an ArgoCD PreSync/PostSync/etc. hook that gets **deleted and recreated on every single sync**, not just the first one. Never put a `helm.sh/hook` annotation on a resource that needs to persist across syncs (`Namespace`, a `PersistentVolumeClaim`, anything stateful) — confirmed via `argocd-application-controller` logs that this silently wiped the `Namespace` (cascading to delete the avatar PVC) on every deploy for a full day before being caught (`templates/namespace.yaml`, fixed in commit `edb26a6` by switching to `argocd.argoproj.io/sync-wave` instead, which orders apply timing without delete+recreate semantics). Only use `helm.sh/hook` for resources that are genuinely meant to be disposable per-sync (`migrate-job.yaml`'s Job, `externalsecret.yaml`'s pre-sync fetch).
- `frontend/vite.config.ts`'s Workbox `navigateFallbackDenylist` must list every server-rendered (non-SPA) path opened via a full-page navigation — not just fetch/XHR targets. It already excluded `/^\/auth\//` for the OIDC redirect; the same failure mode hit `/api/docs` and `/api/openapi.yaml` (opened via `window.open`, a navigation, not a fetch) — Workbox's `NavigationRoute` served the cached `index.html` instead of reaching the backend, so React Router rendered its own 404 for a path the backend actually serves fine. A `runtimeCaching` rule would **not** help here — those only apply to fetch/XHR-mode requests, not navigation-mode ones, which the `NavigationRoute` intercepts first. Any new server-rendered non-SPA route needs adding to the denylist, and the PWA-relevant behavior can only be verified against a production build (`npm run build`) served the production way — `cd backend && STATIC_DIR=../frontend/dist BACKEND_URL=http://localhost:8080 PORT=8081 go run ./cmd/web` in front of the running API, then open :8081 (or the API itself with `STATIC_DIR` set) — `VitePWA`'s service worker doesn't run under `vite dev`, and `vite preview` doesn't proxy `/api`/`/auth` to the Go backend.
- Workbox matches `navigateFallbackDenylist` regexes against `pathname + search`, but `runtimeCaching[].urlPattern` regexes against the **full href** (`https://host/api/...`) — so a `^`-anchored pattern like `/^\/api\//` copied across from the denylist matches nothing and the rule is silently dead, with no build-time or runtime warning. `frontend/vite.config.ts` deliberately has no `runtimeCaching` rule for `/api/` at all, and one must not be added back even in working form: `NetworkFirst` writes authenticated financial responses to disk and then serves the *previous* user's data out of that cache the moment their session expires and the live request starts answering 401. Precache static assets only.
- When testing a production build locally by pointing the Go backend's `STATIC_DIR` at `frontend/dist` (a shortcut; production now serves the SPA from `cmd/web`, see above), set `STATIC_DIR` **after** `source .env`, not before — `.env` itself defines `STATIC_DIR=` (empty), so sourcing it later silently clobbers an already-exported value back to empty and the backend falls back to its plain 404 handler instead of serving the SPA.
- Any float parsed from user input that feeds money math must be rejected with `math.IsNaN`/`math.IsInf` at the boundary, **and** the DB-level CHECK must include `x = x`. Neither layer catches a `NaN` on its own: Postgres orders `NaN` above every non-NaN value, so `CHECK (percentage >= 0)` is satisfied by it, and in Go every comparison against a NaN is false, so range guards like `pct < 0 || pct > 100` fall open too. That let a `NaN` pot-split percentage through both and into `domain.LargestRemainderSplit`, where `int64(NaN)` wraps to the most negative int64 and the remainder-redistribution loop effectively never terminates — inside the open transaction of a period close. `parseSplitPercentage` (`period_handlers.go`) and the importer's percentage parsing reject it at the boundary now; `pot_splits_percentage_finite` (migration 0018, `percentage >= 0 AND percentage <= 100 AND percentage = percentage`) is the backstop.
- `income_transactions` and `transactions` (itemized income/expense line items) both have a `PUT` edit endpoint (`/api/income-transactions/{id}`, `/api/transactions/{id}`) that only touches `amountCents`/`description`/`txDate` (and, for expenses, the destination) on that one row, and only while the row is `expected`: a paid/received row returns `409 transaction_paid` and changes only through `POST .../mark-expected` (open month only) or delete. `POST .../mark-paid` / `mark-received` settles an expected row with its real date and amount. `IncomeTransactions.tsx`/`MonthTransactions.tsx` expose this as an Expected badge, full inline/bottom-sheet edit for expected rows, and mark-paid / back-to-expected actions. The expense-side endpoint (`handleUpdateTransaction`) existed since before this UI did; the income-side one (`handleUpdateIncomeTransaction`) was added alongside it for symmetry.
- Two Mantine `NumberInput`s that mirror each other (e.g. `MonthOverview.tsx`'s pot-split percentage/amount pair) must each read their displayed `value` from their **own** local state, updated only by their **own** `onChange` — never from a value recomputed through the other field on every keystroke. Feeding a derived/round-tripped value back into the same controlled input the user is actively typing into fights the caret on each re-render (Mantine reformats the value every render) and garbles fast typing into nonsense (typing "300" landed as "€ 002,97"). The fix pattern: two independent state maps (`splitEdits` for percentage, `splitAmountEdits` for amount), where editing one field writes its own raw value to its own map and *derives* an update to the other map as a side effect — never reads its own displayed value back through that derivation.
- `pot_ledger` manual entries (deposit/withdrawal/adjustment/opening_balance — not the auto-generated `allocation`/`carryover_out` rows) have a `PATCH /api/pot-entries/{id}` endpoint (`handleUpdatePotEntry`) that edits `amountCents` only, same withdrawal-sign-flip rule as create. `PotDetail.tsx` exposes it as a pencil icon next to the existing trash icon (desktop inline edit, mobile tap-to-edit BottomSheet). Rows linked to a transaction are read-only (see the ledger bullet above), and a withdrawal booked into a closed month can't be edited or deleted because that month's surplus already includes it. This is a *different* screen/feature from the itemized-transaction edit above — don't conflate "pot deposit amount" with "itemized transaction line item amount" when asked to add an edit affordance for "the transactions in a period".
- Months close in order: `POST /api/periods/{id}/close` fails with `409 previous_period_open` while the calendar month before it exists and is open. Closing out of order used to strand that earlier month, because its own close has to write a carryover into a month that is by then closed.
- A paid transaction with a destination only books its deposit when a budget line in that month sums the category's transactions (`ledger.SyncTransactionLedger` returns `ErrLineNotTracked`, the API answers `409 line_not_tracked`). Tests and seeders that create a linked transaction must give the month a tracking line for its category first.
- The carryover income entry is read-only over the API (`409 carryover_entry`); it only changes by reopening the month it came from. A pot's `kind` cannot change once the pot is in use, and a pot with a non-zero balance cannot be archived (`409 pot_not_empty`).
- `POST /api/periods/{id}/reopen` fails with `409 next_period_closed` if the chronologically next period is still `closed` — reopening blocked. To reopen several closed periods at once (e.g. a multi-month data fix), reopen in **reverse** chronological order (latest month first) so each next-period check already passes; reclose afterward in forward chronological order.
- Destructive period/year actions in prod (`DELETE /api/periods/{id}`, year lock/unlock, import wipe/reset) require a fresh step-up reauth (`GET /api/reauth-status` → `{"fresh":false}` blocks them with `401`) that only a real browser popup round-trip through Authentik can satisfy — a plain `fetch()` replay of the session cookie (e.g. from a scripted browser-automation session) cannot pass this, even though it carries a valid session. `DEV_FAKE_AUTH=true` bypasses it locally, which is why this only surfaces against a real deployed environment.

- **Closing a period lives in one place**: `ledger.ClosePeriod` (`backend/internal/ledger/close.go`).
  `handleClosePeriod` and `importer.closePeriod` are thin callers. Until 2026-12-21 they were two
  hand-kept copies that drifted five times (split validation, the zero-splits guard, the
  `target_cents_at_close` snapshot, the year-lock checks, the archived-pot filter and split order),
  each time with real consequences. A new guard or step goes into `ledger.ClosePeriod`; the callers
  differ only through `ledger.CloseOptions` (entry date, the month template for the next period, and
  the importer leaving a month without splits open instead of refusing it).

- The trends endpoints use **synthetic id 0** for the rows that have no entity of their own:
  carryover income entries (`source_id IS NULL`) in `/api/trends/income-sources`, and label-only
  budget lines (`category_id IS NULL`) in `/api/trends/category-totals`. Both exist so the
  per-month sums still equal `monthly-totals`' own totals — the inner joins they replaced were
  silently dropping those rows. The backend sends an English placeholder name; the label is
  resolved client-side (`lib/incomeSourceLabel.ts`, `lib/categoryLabel.ts`). A widget that
  derives its own "uncategorised" remainder from the gap between the category sum and the year
  total must exclude the id-0 bucket, or it counts it twice.

- `/api/trends/pot-balances` buckets a ledger row by its **period**, falling back to `entry_date`
  only when there is no period: imported allocations all carry the same meaningless import date,
  so `entry_date` alone is not a usable time axis. Its `inflow`/`outflow` maps always carry their
  natural sign, and an `adjustment` is classified by its own sign rather than lumped into
  outflow — a positive correction is money arriving. `interest` (yearly bank interest, always
  positive) is inflow. `opening_balance` can only be created on an empty pot ledger, and on a kid it is per owner: each of the kid's `ours` and `theirs` sub-accounts takes its own opening balance while that sub-account is empty.

- The xlsx export checks its writes through the `cellWriter` wrapper in `export_handlers.go`
  instead of discarding every `SetCellValue` error. Keep using it for new cells: the whole point
  is that a failed write can no longer be served as a 200 with a silently truncated workbook.

## Dev setup

```bash
cp .env.example .env
make dev   # postgres + dex in docker, backend :8080, frontend :5173
```

`.env.example` ships `DEV_FAKE_AUTH=false` and `ENV=development`, so local login
goes through the dex container `make dev` starts (static users in
`deploy/dex/config.yaml`). Setting `DEV_FAKE_AUTH=true` bypasses OIDC entirely —
including the step-up reauth popup used for destructive actions (delete period,
lock/unlock year, import wipe/reset), which is then granted automatically with no
Authentik round trip. `config.Load` refuses to start with `DEV_FAKE_AUTH=true`
unless `ENV=development`, and `ENV` defaults to `production` when unset.

To fill the local database with a deterministic, realistic-looking demo
dataset (year 2026 — income, categories, ~900 transactions, pots, kid
savings), run `make seed-demo` (add `ARGS=--wipe` to replace an existing
demo dataset). It's `backend/cmd/seeddemo`, refuses to run against anything
but a localhost/127.0.0.1 `DATABASE_URL`/`--dsn`, and always runs inside one
transaction.

For a bigger, multi-year dataset shaped like a real household (2024-2026,
~3,100 transactions, linked savings, expected rows in December, a booked
withdrawal), run `make seed-realistic` (`backend/cmd/seedrealistic`). It
**wipes all app data** in the local database first (users, sessions,
tokens and the audit log are kept), loads the embedded, fully synthetic
`dataset.json` through the real importer so closed months carry genuine
allocations, and has the same localhost-only guard.

## Testing

```bash
make test              # unit tests (Go + vitest)
make test-integration  # needs running postgres
cd frontend && npx tsc -b        # type check (-b, not --noEmit: see gotchas)
```

CI runs all three on every PR via `.github/workflows/ci.yml`.

Integration tests (`//go:build integration`) all share **one** database, and `go test ./...`
runs packages in parallel — so two tests in different packages can be writing at the same
moment. Three rules follow from that, each of which has already broken CI:

- **Pick a year nobody else uses** and treat it as yours. Existing tests sit in 2023-2027 and
  2040-2099; grep before you claim one. Clean up in `t.Cleanup`.
- **Scope every assertion to your own fixture**, down to the month. A count over a whole year
  will eventually pick up another package's rows and fail a test that has nothing wrong with it.
- **Never depend on data that merely happens to exist.** A developer database has the demo
  dataset in it; CI's is freshly migrated and empty. The carryover pot is the trap here — the
  schema permits exactly one unarchived one, so a test that needs it cannot create a second;
  use the `carryoverPotID` helper, which creates one when the database has none.

Run anything you are unsure about against an empty database before pushing:

```bash
docker run -d --name hf-test -e POSTGRES_USER=homefinance -e POSTGRES_PASSWORD=homefinance \
  -e POSTGRES_DB=homefinance -p 5434:5432 postgres:18-alpine
export DATABASE_URL='postgres://homefinance:homefinance@localhost:5434/homefinance?sslmode=disable'
cd backend && go run ./cmd/server --migrate-only && go test -tags integration ./...
```

## Release process

One weekly release, plus a separate patch release for security fixes. Nothing here is
done by hand except merging the release PR.

**Week (Mon-Fri).** Renovate opens grouped PRs before 06:00 (one each for Go modules, npm
runtime deps, npm dev deps, Dockerfile base images, CI/dev tooling) and they auto-merge
through GitHub's native auto-merge once the required checks pass (`Backend`, `Frontend`,
`Docker build`, `E2E`; ruleset on `main`). Go modules, npm runtime deps and base images are
`fix(deps)` so they land in the release; dev/CI tooling is `chore(deps)` and does not.
Non-security npm/Go updates wait 3 days (`minimumReleaseAge`). **Majors** are only created
on Friday mornings, labelled `major`, and never auto-merge: review them Friday evening or
Saturday (`weekly-notices.yml` lists them on Friday 16:00 UTC).

**Sunday.** release-please keeps one release PR open all week. Merge it **before 18:00** so
the image is built and Renovate on the homelab (a separate repo and process) picks it up
Monday morning. The build takes a few minutes. `weekly-notices.yml` reminds at 12:00 UTC
if it is still open. Every weekly release is a **minor** (`versioning: always-bump-minor`),
even a fixes-only week; patch versions are reserved for hotfixes, so the two series can
never collide and no hotfix ever has to be synced back into `main`.

**Security fixes.** A CVE produces two PRs: one on `main` (merged at any time, no schedule
or age wait, ships with the next weekly release) and one on `release/X.Y.x`, the hotfix
branch of the live release. Merging that one makes release-please open a patch release PR
(`1.27.1`) there; `hotfix-notify.yml` opens an issue assigned to the owner. Merging that
release PR builds and publishes the patch image alone, without the week's other changes.
(As of 2026-12-04 this path is built and each part tested, but no real CVE has gone through
it yet: if the first one misbehaves, check that Renovate's `vulnerabilityAlerts` really
re-enables updates on `release/*` after the rule that disables them there.)
A base-image CVE has no advisory, so Renovate opens no PR for it: `image-scan.yml` scans
the live image daily and opens an issue; an urgent one needs a hotfix prepared by hand.

**First release with the web image (one time).** The release that introduces the two-pod
layout is the first to push `ghcr.io/wouterdamman/home-finance-web`, and a new GHCR package
starts out private. The cluster pulls without credentials, and bumping the homelab pin
prunes the old single Deployment while the `home-finance` Service switches to the web pods,
so a private web image is a full outage with nothing to fall back to. After that release
finishes and before bumping the pin: set the package to public, give the repository Actions
access in its package settings (the cleanup job needs it), and confirm an anonymous pull works
with `docker buildx imagetools inspect ghcr.io/wouterdamman/home-finance-web:<version>`.

**Moving parts**
- `release.yml`: release-please (on `main` and `release/**`, `target-branch` = the branch it
  runs on), image build, cleanup, and the `release-branch` job. `latest` only moves for the
  highest version, so a late hotfix cannot move it backwards.
- `cut-release-branch.yml` + `.github/scripts/cut-release-branch.sh`: after each weekly
  release, create `release/X.Y.x` from the tag, set release-please to `always-bump-patch`,
  copy main's `.github/workflows` and `.github/scripts` onto it, and delete the previous
  `release/*` branch. Run it by hand (`workflow_dispatch`, input `tag`) to re-sync the
  workflows on an existing branch.
- GitHub App `home-finance-release` (variable `RELEASE_APP_ID`, secret
  `RELEASE_APP_PRIVATE_KEY`; contents, pull-requests and workflows write). Release-please
  and the branch cut use its token, not `GITHUB_TOKEN`.

**Gotchas that each cost time**
- Pushes and PRs made with `GITHUB_TOKEN` trigger no workflows, so a release PR created
  with it never ran CI and, with the required checks, could never be merged. Use the App token.
- A branch runs the workflows that are *on that branch*. `release/X.Y.x` is cut from an old
  tag, so it only works because the cut copies main's current workflows onto it. A new or
  changed workflow only reaches the existing release branch after re-running the cut workflow.
- Two rulesets: `main` and `release-branches` (`release/**`). The latter requires the same
  four checks, has no delete restriction (the cut deletes the old branch) and lists the App
  as bypass actor, because its own pushes (branch creation, workflow sync) cannot carry checks.
- The image is built by cross-compiling (`--platform=$BUILDPLATFORM`), not under QEMU: the
  arm64 half was most of a 15 minute release, now a few minutes. Do not add a `RUN` to the
  final Dockerfile stage; CI builds both architectures without QEMU and fails if one appears.
- `chore(deps)` never triggers a release; if a dependency that ships is bumped under that
  type, the release PR will not mention it. The rules in `renovate.json` set the types.
