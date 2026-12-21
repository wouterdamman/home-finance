<div align="center">

# Home Finance

**A self-hosted family budget tracker.**
Plan the month, record what was really paid, save into pots and kids' accounts from the same transaction, and see where the money goes.

[![CI](https://github.com/wouterdamman/home-finance/actions/workflows/ci.yml/badge.svg)](https://github.com/wouterdamman/home-finance/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/wouterdamman/home-finance?sort=semver)](https://github.com/wouterdamman/home-finance/releases)
[![License: MIT](https://img.shields.io/badge/license-MIT-green.svg)](LICENSE)

English · Nederlands — desktop and a real mobile layout — four themes

</div>

<p align="center">
  <img src="docs/screenshots/dashboard.jpg" alt="Year overview: income, expenses, surplus and savings per month" width="100%">
</p>

## What it does

Built to replace a fragile, hand-maintained Excel workbook, so it follows the way a household
actually runs its money: one joint account, a budget per month, and savings that live in pots.

<table>
  <tr>
    <td width="50%" valign="top">
      <img src="docs/screenshots/month.jpg" alt="A month: income, budget lines and actuals per category">
      <h4>Month by month</h4>
      Income and expenses per category with budget against actual at a glance. Rows start as
      <em>expected</em> and are locked once marked paid with the real date and amount; a month
      cannot be closed while expected rows remain. Closing December opens the new year for you.
    </td>
    <td width="50%" valign="top">
      <img src="docs/screenshots/pots.jpg" alt="Savings pots with goals and progress">
      <h4>Savings without double entry</h4>
      Give a transaction a pot or a kid as destination and the deposit lands in that ledger on its
      own. Pots have goals, interest and an automatic percentage split of each month's surplus.
      Withdrawals can be booked into a month and count towards its surplus.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <img src="docs/screenshots/trends.jpg" alt="Trends dashboard with a money-flow Sankey">
      <h4>Trends</h4>
      A dashboard you arrange yourself: a money-flow Sankey from income sources to categories and
      what is left over, category share, savings rate, pot balances and goals, recurring payments,
      multi-year trends and a month-against-month comparison.
    </td>
    <td width="50%" valign="top">
      <img src="docs/screenshots/profile.jpg" alt="Profile settings with theme and chart palette">
      <h4>Your look, by day and by night</h4>
      Dark, Grey, Light and Pastel. Pick one, or switch between a day and an evening theme at set
      times or at sunrise and sunset (computed on the device). Charts come in a vivid, a pastel and
      a colour-blind-safe palette.
    </td>
  </tr>
</table>

<p align="center">
  <img src="docs/screenshots/themes.jpg" alt="The same year overview in the Dark, Grey, Light and Pastel themes" width="100%">
</p>

<p align="center">
  <img src="docs/screenshots/mobile.jpg" alt="Mobile layout: year overview, a month and savings pots" width="100%">
</p>

**Also in the box**

- A separate mobile layout below tablet width (bottom tabs, list rows, bottom sheets), installable as a PWA
- Kids' savings, keeping the household's money and the kid's own money apart
- Excel export and import in English or Dutch
- A full backup as one file, and a verified restore
- Admin and user roles, a full audit log, and step-up re-authentication before destructive actions
- A read-only token API for Home Assistant and other integrations

The full history is in [`CHANGELOG.md`](CHANGELOG.md), generated per release.

## How it runs

```mermaid
flowchart LR
  browser([Browser / PWA]) --> gw[Gateway or Ingress]
  gw --> web["home-finance-web<br/>Go static server + reverse proxy"]
  web -- "/api/, /auth/" --> api["home-finance<br/>Go API"]
  api --> db[(PostgreSQL)]
  api --> oidc[OIDC provider]
```

Two small images, both on distroless and running as non-root:

| Image | What it is |
|---|---|
| `ghcr.io/wouterdamman/home-finance-web` | Serves the built React app and forwards `/api/` and `/auth/` to the API. Standard library only, no secrets, no database access. |
| `ghcr.io/wouterdamman/home-finance` | The Go API: sessions, OIDC login, migrations, all data access. Reachable only from the web pods. |

| Layer | Technology |
|---|---|
| Backend | Go, chi, pgx/v5, goose migrations |
| Frontend | React 19, Vite, Mantine v9, TanStack Query v5, vendored Inter font |
| Database | PostgreSQL (CloudNativePG in production) |
| Auth | OIDC with a backend-for-frontend session (HttpOnly cookie); no passwords of its own |
| Deploy | Kubernetes + Helm, Gateway API or Ingress, Cilium network policies |

## Quick start (local development)

You need Docker (or Podman), Go 1.26+ and Node 22+.

```bash
cp .env.example .env
make dev          # postgres + dex, API on :8080, frontend on :5173
make seed-demo    # optional: a synthetic demo year to click through
```

Open http://localhost:5173 and log in through the local dex container
(`deploy/dex/config.yaml`: `wouter@example.com` / `password`), or set `DEV_FAKE_AUTH=true`
with `ENV=development` to skip OIDC.

`make seed-realistic` loads a larger synthetic dataset instead: three years with expected and
paid rows, linked savings, a booked withdrawal and pot goals. Both seeders use invented names,
wipe only local app data, and refuse to run against anything but a localhost database.

```bash
make test               # unit tests, backend and frontend
make test-integration   # integration tests (needs the local postgres)
make lint               # go vet + golangci-lint
make build-image        # both images, locally
```

## Running it for real

Deploy with the bundled Helm chart. A minimal values file:

```yaml
# my-values.yaml
oidc:
  issuerURL: https://auth.example.com/application/o/home-finance/
  clientID: home-finance
  redirectURL: https://finance.example.com/auth/callback
  existingSecret: home-finance-oidc   # Secret holding the OIDC client secret
httproutes:
  - enabled: true
    name: home-finance
    hostname: finance.example.com
    path: /
    gateway: { name: my-gateway, namespace: gateway-system, sectionName: https }
    backend: { name: home-finance, port: 80 }
env:
  INITIAL_ADMIN_EMAILS: you@example.com
```

```bash
helm upgrade --install home-finance deploy/helm/home-finance -f my-values.yaml
```

You need an OIDC provider (Authentik, Keycloak, Authelia or any other standards-compliant one)
and a PostgreSQL database. Prefer a classic Ingress? Set `httproutes: []` and enable `ingress`.
[docs/DEPLOYMENT.md](docs/DEPLOYMENT.md) has the full environment reference, database and
object-storage setup, network policies and the release process.

## Documentation

| | |
|---|---|
| [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md) | Environment variables, the two containers, Helm, network policies, releasing |
| [docs/API.md](docs/API.md) | REST API reference |
| [docs/INTEGRATIONS.md](docs/INTEGRATIONS.md) | Read-only token API and a Home Assistant cookbook |
| [AGENTS.md](AGENTS.md) | Conventions and architecture decisions, for people and coding agents alike |

## License

[MIT](LICENSE). The Inter font is bundled under the SIL Open Font License 1.1
(`frontend/src/assets/fonts/Inter-LICENSE.txt`).
