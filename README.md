# Home Finance

A self-hosted family budget tracker: track monthly income and expenses, save into goal-based
pots and kids' accounts from the same transaction you already enter, and see where the money
actually goes with a Trends dashboard. Built to replace a fragile, manually-maintained Excel
workflow. The interface is available in English and Dutch.

<p align="center">
  <img src="docs/screenshots/dashboard.jpg" alt="Year dashboard" width="100%">
</p>
<p align="center">
  <img src="docs/screenshots/trends.jpg" alt="Trends dashboard" width="65%">
  <img src="docs/screenshots/mobile.jpg" alt="Mobile view" width="30%">
</p>
<p align="center">
  <img src="docs/screenshots/month-savings.jpg" alt="Month transactions with expected and paid rows, each saving linked to a kid or pot" width="49%">
  <img src="docs/screenshots/month-withdrawal.jpg" alt="Savings withdrawal booked into a month and counted in the surplus" width="49%">
</p>
<p align="center">
  <img src="docs/screenshots/money-flow.jpg" alt="Sankey diagram of income flowing into categories and savings pots" width="100%">
</p>

## Features

- **Monthly budget tracking** — income and expenses per category, budget-vs-actual at a glance
- **Expected and paid** — rows you plan (or that a new month copies from the last one) start as
  *expected*; marking one paid asks for the real date and amount and locks it. A month cannot be
  closed while expected rows remain
- **Savings without double entry** — give a transaction a pot or a kid as its destination and
  the deposit appears in that ledger on its own. Pots and kid accounts are sub-accounts of the
  joint account, so every deposit starts as a transaction in the month; destinations can be
  preset per description or per category
- **Savings pots** — a ledger per pot with goals, interest, and automatic percentage-based
  allocation of each month's surplus on close
- **Withdrawals that show up in the month** — money taken out of a pot or a kid's account can be
  booked into a month, listed in its own section and counted in the surplus (income − expenses +
  withdrawals), so a big purchase paid partly from savings shows its real cost
- **Trends dashboard** — a modular board you arrange yourself: income per source, where each
  category's money goes, savings-pot balances and goals, savings rate, the biggest recurring
  payments, and a Sankey of income flowing into categories and pots — plus category breakdowns,
  multi-period comparisons, all-time trends and a month-vs-month drill-down
- **Excel export/import** in English or Dutch (export follows the app language; import reads
  both), including a one-time migration path from a legacy spreadsheet
- **Role-based access** (admin/user) with a full audit log and step-up re-authentication on
  destructive actions
- **A real mobile app feel** below tablet width — a separate mobile IA (bottom tabs, list rows,
  bottom sheets), not a shrunk-down desktop layout
- **Kids' savings tracking**, with the household's own money and the kid's own money kept apart

Full history in [`CHANGELOG.md`](CHANGELOG.md) (auto-generated per release) — this list stays a
short summary on purpose.

## Stack

| Layer | Technology |
|---|---|
| Backend | Go, chi, pgx/v5, goose migrations |
| Frontend | React 19, Vite, Mantine v9, TanStack Query v5 |
| Database | PostgreSQL (CloudNativePG in prod) |
| Auth | OIDC/BFF — HttpOnly session cookie |
| Deploy | Kubernetes + Helm, two GHCR images: `home-finance` (API) and `home-finance-web` (SPA server + reverse proxy) |

## Quick start (local dev)

**Prerequisites:** Docker, Go 1.26+ (`backend/go.mod`), Node 22+ (CI and the image build on 24)

```bash
cp .env.example .env
make dev          # starts postgres + dex, backend on :8080, frontend on :5173
make seed-demo    # optional: fill the database with a demo year to click through
```

For a larger, more realistic dataset (three years, expected and paid rows, linked savings, a
booked withdrawal, pot goals) run `make seed-realistic` instead. It is fully synthetic, wipes
the local app data first, and refuses to run against anything but a localhost database.

`make seed-demo` generates a deterministic demo year (income sources, categories, ~900
transactions, savings pots, kids' savings) with invented names, so there is something realistic
to develop against without using real household data. It refuses to run against anything but a
localhost database; add `ARGS=--wipe` to replace an existing demo dataset.

Open http://localhost:5173 — dev login is via the local dex container
(`deploy/dex/config.yaml`: `wouter@example.com` / `password`). Set `DEV_FAKE_AUTH=true` to skip
OIDC entirely instead (only works with `ENV=development`).

```bash
make test                    # unit tests (backend + frontend)
make test-integration        # integration tests (needs running postgres)
make lint                    # go vet + golangci-lint + eslint
make build-image             # build docker image locally
```

## Running it for real

The intended deployment target is Kubernetes via the bundled Helm chart:

```bash
helm upgrade --install home-finance deploy/helm/home-finance \
  --set oidc.issuerURL=https://auth.example.com/application/o/home-finance/ \
  --set oidc.clientID=home-finance \
  --set ingress.host=finance.example.com \
  --set env.INITIAL_ADMIN_EMAILS=you@example.com \
  --set oidc.existingSecret=home-finance-oidc
```

You'll need an OIDC provider (Authentik, Keycloak, Authelia, anything standards-compliant) — this
app has no password-based login of its own by design. See **[docs/DEPLOYMENT.md](docs/DEPLOYMENT.md)**
for the full environment-variable reference, object-storage setup, database migrations, and the
release process.

## Documentation

- **[docs/DEPLOYMENT.md](docs/DEPLOYMENT.md)** — environment variables, Kubernetes/Helm, object storage, releasing
- **[docs/API.md](docs/API.md)** — full REST API reference
- **[docs/INTEGRATIONS.md](docs/INTEGRATIONS.md)** — read-only token API and Home Assistant cookbook
- **[AGENTS.md](AGENTS.md)** — conventions and architecture notes, for humans and AI coding agents alike
