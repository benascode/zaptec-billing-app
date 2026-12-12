<p align="center">
  <img src=".github/assets/banner.svg" alt="zaptec-billing-app: Zaptec API to zaptecctl and PostgreSQL, monthly invoices with Swiss QR-bill and an annual report by e-mail" width="100%">
</p>

<p align="center">
  <a href="https://github.com/benascode/zaptec-billing-app/actions/workflows/ci.yml"><img src="https://github.com/benascode/zaptec-billing-app/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue" alt="License: MIT"></a>
  <img src="https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white" alt="Go 1.27">
  <img src="https://img.shields.io/badge/PostgreSQL-19-4169E1?logo=postgresql&logoColor=white" alt="PostgreSQL 19">
</p>

# zaptec-billing-app

Bills the electricity of shared EV chargers. `zaptecctl` copies the charge
history of one or more [Zaptec](https://zaptec.com) installations into PostgreSQL, sends
every user a monthly invoice as PDF with a Swiss QR-bill and sends an annual
report. It runs on OpenShift/Kubernetes as CronJobs or on any Docker host
(Mac, Raspberry Pi, Linux) with Docker Compose.

## Contents

- [Features](#features)
- [How it works](#how-it-works)
- [Requirements](#requirements)
- [Quick start (Docker Compose)](#quick-start-docker-compose)
- [Configuration](#configuration)
- [Usage](#usage)
- [Deployment to OpenShift](#deployment-to-openshift)
- [Operations](#operations)
- [Security](#security)
- [Design notes](#design-notes)
- [Limitations](#limitations)
- [Development](#development)
- [License](#license)

## Features

- **Charge history** from the Zaptec cloud API (`/api/sessions/archived`,
  the successor of `/api/chargehistory`, which Zaptec removes on
  1 January 2027): all result pages, 31-day windows; sessions of the last
  month are re-read, so corrections are picked up and voided or replaced
  sessions are removed.
- **Monthly invoice per user** for the previous month: energy, price per kWh
  (VAT included; fixed or by date, e.g. quarterly), net amount, VAT and
  total, rounded to 5 Rappen.
- **Invoices, report and mails in German, French, Italian or English**,
  per user if needed; the payment part uses the labels of the SIX style
  guide in each language.
- **Swiss QR-bill** payment part following the Swiss Implementation
  Guidelines 2.3: QR-IBAN with QR reference or IBAN with creditor
  reference (ISO 11649), structured addresses, QR code with Swiss cross,
  receipt and payment part. IBAN, reference check digits and field lengths
  are validated before anything is sent.
- **Own payment reference per invoice**: prefix (optional), customer number
  and month, e.g. customer 4 for November 2026: QR reference
  `00 00000 00000 00000 00420 26110` or creditor reference
  `RF10 0000 0420 2611`. The customer number is assigned on the first
  invoice and kept; the reference is stored with the invoice record.
- **Annual report** with the monthly energy and costs of every user (for
  invoiced months exactly what was invoiced) and what was paid, sent only
  to the administrator (`REPORT_TO`).
- **Payment matching:** `payments import` reads the bank's camt.054 or
  camt.053 file (ISO 20022, any version) and matches booked CHF credits to
  the invoices by reference; `payments open` lists open, partly paid and
  overpaid invoices and payments that match no invoice. A file can be
  imported again without counting payments twice.
- **Sent once**: every sent invoice and report is recorded in the database;
  a repeated or retried run only sends what is missing, and parallel runs
  are blocked by a database lock.
- **Dry run**: writes PDFs and mail texts to a directory instead of sending.
- **Two ways to run**: Kubernetes CronJobs (OpenShift/APPUiO) or one
  long-running container with a built-in schedule (Docker Compose).
- **No installation data in the repository**: names, addresses, IBAN and
  credentials only come from environment variables.

## How it works

```mermaid
flowchart LR
    Z[Zaptec API] -->|collect| C[zaptecctl]
    C <--> P[(PostgreSQL)]
    C -->|invoice: PDF with QR-bill| U[Users]
    C -->|report: annual PDF| R[Administrator]
```

1. **collect** (hourly) reads the charge history and upserts it into
   `charge_sessions`, per installation. The first run goes back
   `ZAPTEC_HISTORY_MONTHS`; later runs start one month before the newest
   stored session of that installation (a newly added installation starts
   with its full history).
2. **invoice** (1st of the month, 06:00) collects first, sums the energy per
   user for the previous month (by the session's end time, `TZ`), prices it,
   renders the invoice with the QR-bill and mails it. Users who already got
   theirs are skipped.
3. **report** (1 January, 07:00) collects first, renders the annual report
   for the previous year and mails it once.
4. **payments import** (by hand, whenever the bank file is there) stores
   the incoming payments; invoices count as paid when the payments with
   their reference add up to the invoiced amount.

Before invoicing or reporting an older period, collect reads back to its
start, so the data is complete even on a fresh database.

On OpenShift these are three CronJobs; with Docker Compose `zaptecctl run`
runs all three on the same schedule.

## Requirements

| What | Version / note |
| --- | --- |
| Zaptec account | a user with the owner role on the installation(s) (Zaptec portal) |
| Zaptec users | authentication required on the installation; every resident is a Zaptec user with an e-mail address, RFID tags assigned to the user. Sessions without a user cannot be billed: `check`, the invoice run and the annual report warn about them |
| SMTP account | STARTTLS on 587 or TLS on 465 |
| IBAN or QR-IBAN | of the payee; references are generated per invoice |
| Docker host | Docker Engine or Docker Desktop with Compose v2; amd64 or arm64 |
| or Kubernetes | OpenShift 4 / Kubernetes 1.27+ (CronJob `timeZone`), a project/namespace and a token that may manage its resources |

## Quick start (Docker Compose)

```bash
git clone https://github.com/benascode/zaptec-billing-app.git
cd zaptec-billing-app/docker-compose
cp .env.example .env          # fill in, see Configuration
docker compose up -d --build  # PostgreSQL + zaptecctl run
docker compose logs -f zaptecctl
```

All Docker Compose commands run in `docker-compose/`. (Upgrading from a
version with `compose.yml` in the repository root: move `.env` and the
contents of `logo/` and `output/` into `docker-compose/`; the database
volume stays the same.) Check the result
before the first real run (writes to `docker-compose/output/`):

```bash
docker compose run --rm --user "$(id -u):$(id -g)" zaptecctl invoice --dry-run
```

`--user` lets the container write to `output/` as your user (Linux; Docker
Desktop on a Mac does not need it). Without `--build`, Compose pulls the
released image `ghcr.io/benascode/zaptec-billing-app:${ZAPTEC_BILLING_VERSION}`.

To print a logo on invoices and report, put a PNG or JPEG into
`docker-compose/logo/`
and set `LOGO_FILE=/logo/<file>`.

## Configuration

All settings are environment variables: `.env` for Docker Compose, GitHub
environment secrets for OpenShift. `docker-compose/.env.example` lists them with example
values (the SIX sample payee).

**Zaptec and database**

| Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `ZAPTEC_USERNAME`, `ZAPTEC_PASSWORD` | yes | | Zaptec portal user |
| `ZAPTEC_INSTALLATION_ID` | one of the two | | installation ID (UUID) |
| `ZAPTEC_INSTALLATION_IDS` | one of the two | | several installation IDs, comma-separated; a user who charged at more than one gets one invoice with a line per installation and price (at most three per month) |
| `ZAPTEC_HISTORY_MONTHS` | | `13` | how far the first collect run goes back |
| `POSTGRES_DB`, `POSTGRES_USER`, `POSTGRES_PASSWORD` | yes | | used by the postgres container and by zaptecctl |
| `POSTGRES_HOST`, `POSTGRES_PORT`, `POSTGRES_SSLMODE` | | `localhost`, `5432`, `prefer` | set by `docker-compose/compose.yml` and the manifests |
| `DATABASE_URL` | | | connection string, replaces the `POSTGRES_*` settings |

**Mail**

| Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `SMTP_HOST`, `SMTP_USERNAME`, `SMTP_PASSWORD` | yes¹ | | SMTP server and login |
| `SMTP_PORT` | | `587` | 587 = STARTTLS (required), 465 = TLS |
| `MAIL_FROM` | yes¹ | | sender address |
| `MAIL_FROM_NAME`, `MAIL_SIGNATURE` | | | sender name, closing line of the mails |

**Invoice**

| Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `TARIFF_CHF_PER_KWH` | one of the two | | price per kWh, VAT included |
| `TARIFF_SCHEDULE` | one of the two | | prices by date: `YYYY-MM-DD=price` entries, comma-separated on one line; a price applies from 00:00 of its day until the next one; a session is priced by its end time; at most three prices per month; one invoice line per installation and price, at most three per user and month |
| `TARIFF_NAME` | yes | | shown on the invoice, e.g. `Hochtarif` |
| `VAT_PERCENT` | yes | | VAT contained in the price, e.g. `8.1` |
| `CREDITOR_NAME`, `CREDITOR_STREET`, `CREDITOR_BUILDING_NUMBER`, `CREDITOR_POSTCODE`, `CREDITOR_TOWN` | yes² | | payee |
| `CREDITOR_COUNTRY` | | `CH` | |
| `CREDITOR_IBAN` | yes | | IBAN of the payee: a QR-IBAN gives QR references, a normal IBAN creditor references (RF) |
| `PAYMENT_REFERENCE_PREFIX` | no | | digits in front of every reference (at most 12 with a QR-IBAN, 9 with an IBAN), e.g. a customer ID the bank requires |
| `PAYMENT_ACCOUNT_IBAN` | no | `CREDITOR_IBAN` (not checked with a QR-IBAN) | account the bank books the payments on; `payments import` skips payments to other accounts in the same file. With a QR-IBAN set the IBAN of the account behind it |
| `DEBTOR_STREET`, `DEBTOR_BUILDING_NUMBER`, `DEBTOR_POSTCODE`, `DEBTOR_TOWN` | yes² | | address of the property, one for all installations and users; the name is the Zaptec user's name |
| `DEBTOR_COUNTRY` | | `CH` | |
| `INVOICE_PLACE` | yes | | place in the date line |

**Report, schedule and other**

| Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `REPORT_TO` | yes³ | | recipient of the annual report (the only one: it shows every user's usage) |
| `REPORT_SALUTATION`, `REPORT_TITLE` | | greeting of the language, empty | first line of the mail, subtitle of the report |
| `INVOICE_LANGUAGE` | | `de` | language of invoices, report and mails: `de`, `fr`, `it` or `en` |
| `USER_LANGUAGES` | | | other languages per user, e.g. `anne@example.com=fr,bob@example.com=en` (Zaptec has no language per user) |
| `COLLECT_INTERVAL` | | `1h` | `run` only |
| `INVOICE_DAY`, `INVOICE_TIME` | | `1`, `06:00` | `run` only (CronJob: `openshift/cronjobs.yml`) |
| `REPORT_TIME` | | `07:00` | `run` only, on 1 January |
| `TZ` | | `Europe/Zurich` | months and schedule (Compose; the OpenShift CronJobs use `Europe/Zurich`) |
| `DRY_RUN` | | `false` | write to `OUTPUT_DIR` instead of mailing; records no invoice, but assigns customer numbers (they are kept for the real run) |
| `OUTPUT_DIR` | | `output` | relative to `/data` in the image |
| `LOGO_FILE` | | | PNG or JPEG for invoice and report |
| `ZAPTEC_BILLING_VERSION` | | `1.1.0` | image tag used by `docker-compose/compose.yml` |

¹ not in dry-run mode. ² street and building number may be empty if the
address has none. ³ for `report` and `run`.

Each command checks only the settings it needs and names the missing ones.

## Usage

```text
zaptecctl collect                          copy the charge history into the database
zaptecctl invoice [--period YYYY-MM] [--dry-run]
zaptecctl report  [--year YYYY] [--dry-run]
zaptecctl run     [--dry-run]              all three on the built-in schedule
zaptecctl check                            settings, database and Zaptec login; sends nothing
zaptecctl payments import FILE...          store the payments of camt.053/054 files ("-" = stdin)
zaptecctl payments open                    invoices not paid exactly, payments without invoice
zaptecctl version
```

Examples with Docker Compose (in `docker-compose/`):

```bash
# Invoices for October again (only users without a recorded invoice get one)
docker compose run --rm zaptecctl invoice --period 2026-10
# Annual report preview
docker compose run --rm --user "$(id -u):$(id -g)" zaptecctl report --year 2026 --dry-run
```

A period or year that is not over yet is refused unless `--dry-run` is set.

### Payments

Download the camt.054 (credit notification) or camt.053 (statement) file
from e-banking; only the database settings are needed.

```bash
# Docker Compose (in docker-compose/)
docker compose run --rm -T zaptecctl payments import - < ~/Downloads/camt054.xml
docker compose run --rm zaptecctl payments open
```

On OpenShift the file goes in through standard input of a one-off pod
with the image, Secret and label of the CronJobs (the label lets the pod
reach the database through the NetworkPolicy):

```bash
image=$(oc get cronjob zaptec-collect -o jsonpath='{.spec.jobTemplate.spec.template.spec.containers[0].image}')
oc run zaptec-payments --rm -i --restart=Never --image="$image" \
  --labels=app.kubernetes.io/component=zaptecctl --overrides='{"spec":{
    "automountServiceAccountToken":false,
    "securityContext":{"runAsNonRoot":true,"seccompProfile":{"type":"RuntimeDefault"}},
    "containers":[{"name":"zaptec-payments","image":"'"$image"'","stdin":true,"args":["payments","import","-"],
      "envFrom":[{"secretRef":{"name":"zaptec-billing-app"}}],
      "env":[{"name":"POSTGRES_HOST","value":"zaptec-database"},{"name":"POSTGRES_SSLMODE","value":"disable"}],
      "securityContext":{"allowPrivilegeEscalation":false,"readOnlyRootFilesystem":true,"capabilities":{"drop":["ALL"]}}}]}}' \
  < ~/Downloads/camt054.xml
```

Only booked credits in CHF with one valid QR or creditor reference on the
payment account (`PAYMENT_ACCOUNT_IBAN`) count. Reversals, pending entries,
other currencies, payments without or with several references and
payments to other accounts are listed as skipped; a reversal of an
imported payment has to be checked by hand. Import either the camt.054 or the camt.053 files of an
account, not both: the bank may give the same payment different
references in the two, and it would count twice (`payments open` then
shows the invoice as overpaid). Invoices sent before references existed are not
tracked.

## Deployment to OpenShift

### Preparation (once per project)

The workflows log in with a service account of the project, not with a
personal token (that one expires). Log in once with your own account
(`oc login --token=… --server=…` from *Copy login command* in the web
console) and create it:

```bash
PROJECT=<your-project>
oc -n "$PROJECT" create serviceaccount zaptec-deployer
oc -n "$PROJECT" create rolebinding zaptec-deployer-edit \
  --clusterrole=edit --serviceaccount="$PROJECT:zaptec-deployer"
oc -n "$PROJECT" apply -f - <<'YAML'
apiVersion: v1
kind: Secret
metadata:
  name: zaptec-deployer-token
  annotations:
    kubernetes.io/service-account.name: zaptec-deployer
type: kubernetes.io/service-account-token
YAML
# Long-lived token for the secret OPENSHIFT_TOKEN (do not print it in shared logs)
oc -n "$PROJECT" get secret zaptec-deployer-token -o jsonpath='{.data.token}' | base64 -d > deployer.token
oc whoami --show-server   # value for OPENSHIFT_SERVER
```

`edit` is enough for everything Deploy and Teardown do; the account cannot
change permissions in the project. Check it with
`oc auth can-i create cronjobs.batch --as=system:serviceaccount:$PROJECT:zaptec-deployer`.
Afterwards revoke your own login token (*web console → user menu → Copy
login command → Display token → API tokens*). To rotate the deployer
token, delete and recreate the Secret `zaptec-deployer-token` and update
`OPENSHIFT_TOKEN`; Teardown leaves the service account in place.

### Deploy and teardown

GitHub Actions deploys a released image (workflow **Deploy**, manual):

1. Create the environment **openshift** (*Settings → Environments*):
   deployment branch `main`, a required reviewer, and these **secrets**:
   `OPENSHIFT_SERVER` (API URL, e.g. `https://api.<cluster>:6443`),
   `OPENSHIFT_TOKEN` (token of a service account with `edit` in the
   project), `OPENSHIFT_PROJECT`, plus every setting from `docker-compose/.env.example`
   under the same name.
2. Release: push a tag `v1.2.3`. **Release** builds the image for amd64 and
   arm64 and pushes `ghcr.io/benascode/zaptec-billing-app:1.2.3` and
   `latest` with a build provenance attestation.
3. *Actions → Deploy → Run workflow* with version `1.2.3`. The workflow
   - writes the Secret `zaptec-billing-app` from the environment secrets,
   - applies `openshift/` with the image pinned by digest,
   - checks that all three CronJobs run exactly that image,
   - waits for PostgreSQL and runs `zaptecctl check` as a smoke test.

To remove it again: *Actions → Teardown → Run workflow*, type `teardown`.
It suspends the CronJobs, waits for running jobs and then deletes
everything: CronJobs (with their Jobs), the database StatefulSet, Service,
NetworkPolicy, the database volume (charge data and the record of sent
invoices; make a `pg_dump` first if you need it) and the Secret. The
deployer's service account stays, so Deploy works again afterwards.

What gets deployed (`openshift/`):

| File | Content |
| --- | --- |
| `database.yml` | StatefulSet `zaptec-database` (PostgreSQL 19, 1 GiB volume) and its Service |
| `cronjobs.yml` | `zaptec-collect` (hourly), `zaptec-invoice` (1st, 06:00), `zaptec-report` (1 Jan, 07:00), time zone Europe/Zurich |
| `networkpolicy.yml` | only the zaptecctl pods may connect to PostgreSQL |
| `kustomization.yml` | ties them together; the image is set by the deploy workflow |

The GHCR package must be public (or the cluster needs a pull secret). The
manifests target OpenShift's restricted SCC, which assigns the user ID; on
plain Kubernetes give the PostgreSQL pod a `runAsUser`/`fsGroup` (70 in the
alpine image). The CronJobs use the time zone Europe/Zurich, `LOGO_FILE`
is not available there (no volume for it).

**GitLab CI (alternative):** `ci/gitlab-ci.yml` runs the same lint, tests
and image build; on a tag it pushes the image to the GitLab registry and
offers the same deploy as a manual job, plus a manual `teardown` job on
`main` that deletes everything the same way. Set it as *CI/CD configuration
file* and create the same variables (masked, protected).

## Operations

```bash
# OpenShift
oc get cronjobs,jobs,pods -l app.kubernetes.io/part-of=zaptec-billing-app
oc create job --from=cronjob/zaptec-invoice invoice-manual   # send missing invoices now
oc logs job/invoice-manual
oc rsh statefulset/zaptec-database psql -c 'table invoices'   # PGUSER/PGDATABASE are set
# Docker Compose (in docker-compose/)
docker compose logs --since 24h zaptecctl
docker compose exec postgres psql -U "$POSTGRES_USER" "$POSTGRES_DB" -c 'table invoices'
```

- **A user has no e-mail address in Zaptec:** the invoice run reports it as
  failed (non-zero exit); add the address in the Zaptec portal and run
  `invoice` again.
- **Mail delivery failed:** run `invoice` again; only missing invoices are
  sent.
- **Backup:** `pg_dump` of the database; the charge history can also be
  collected again from Zaptec.
- **Harmless PostgreSQL messages on OpenShift:** `chmod: /run/postgresql:
  Operation not permitted` (random user ID) and `no usable system locales
  were found` (alpine image) at the first start; the database works.
  `role "1001410000" does not exist` means psql was started without a
  user; in the pod `PGUSER` and `PGDATABASE` are set for that.
- **PostgreSQL major upgrade:** dump, start the new major with an empty
  volume, restore. PGDATA is `/var/lib/postgresql/<major>/docker`.
- **Failed run with Docker Compose:** `run` retries a failed invoice or
  report run hourly for a day. If the host was off at the scheduled time,
  the run is not caught up; run `invoice` or `report` by hand.
- **Zaptec rate limit (HTTP 429):** a request is retried up to three times
  as `Retry-After` says.
- **Parallel runs:** a second `invoice` (or `report`) while one is running
  stops with "another run is in progress".
- **Upgrade from 1.0.x:** the first collect after the upgrade fetches the
  last `ZAPTEC_HISTORY_MONTHS` again to store the installation of each
  session; `PAYMENT_REFERENCE` must be removed (every invoice gets its own
  reference). Invoices sent before keep no reference and are not tracked
  by `payments`. Going back to 1.0.x needs its settings again: a QR-IBAN,
  `PAYMENT_REFERENCE`, `ZAPTEC_INSTALLATION_ID` and `TARIFF_CHF_PER_KWH`,
  each as secret and in the `env` and names list of the deploy workflow
  (or the 1.0.x workflow).
- **Tariff change:** add the new price to `TARIFF_SCHEDULE` (known prices
  can be entered in advance, e.g. a whole year of quarterly prices). Keep
  old entries as long as months at those prices may still be invoiced or
  reported; the annual report shows invoiced months with their invoiced
  amounts. A month with several prices gets one invoice line per price
  (at most three).

## Security

Report vulnerabilities privately, see [SECURITY.md](SECURITY.md).

- Credentials only in `.env` (git-ignored) or GitHub environment secrets;
  the deploy workflow turns them into one Kubernetes Secret. Nothing
  installation-specific is in the repository or the image.
- SMTP requires TLS (STARTTLS mandatory on 587) and verifies the server
  certificate; `ZAPTEC_API_URL` must be HTTPS, redirects are not followed
  and login errors never include the response body.
- Container: distroless static image, non-root (UID 65532 or the
  OpenShift-assigned UID), read-only root file system, all capabilities
  dropped, no service account token.
- PostgreSQL is reachable only from the zaptecctl pods (NetworkPolicy) or,
  with Compose, only inside the Compose network.
- Images are built in GitHub Actions with SBOM and build provenance; base
  images and actions are pinned by digest/SHA.
- Logs contain user IDs, amounts and mail subjects, never credentials.
- Bank files: at most 64 MiB, parsed with Go's `encoding/xml`, which
  resolves no external entities.

## Design notes

- **Go, one binary:** collect, invoice and report share the database and
  configuration code; one small image for amd64 and arm64.
- **Own QR-bill code:** the Go QR-bill libraries are not maintained and
  predate the November 2025 rules (structured addresses only). The payload
  and layout are implemented after the SIX guidelines and tested with the
  SIX example data; QR code by `boombuler/barcode`, PDF by
  `signintech/gopdf`, font Liberation Sans (one of the fonts the style guide
  allows, SIL Open Font License, see `go/internal/document/fonts/LICENSE`).
- **Exact money:** `math/big` rationals, amounts in Rappen; each month is
  rounded to 5 Rappen, net = gross / (1 + VAT), VAT = gross − net.
- **CronJobs on Kubernetes, scheduler with Compose:** CronJobs are the
  Kubernetes way (retries, history, no idle pod); a Docker host has no cron,
  so `run` provides the same schedule there.
- **Invoices on the 1st for the previous month** so every session of the
  month is included (by its end time as recorded by Zaptec); the invoice
  run collects first and stops if the Zaptec API fails.

## Limitations

- Payments are matched only from bank files imported by hand (no bank
  interface such as EBICS); no payment reminders.

## Development

```bash
cd go
go test ./...                       # store tests need TEST_DATABASE_URL
TEST_DATABASE_URL=postgres://test:test@localhost:5432/test?sslmode=disable go test ./internal/store
go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0 run ./...
DOCUMENT_OUT=/tmp go test -run 'TestRender(Invoice|Report)$' ./internal/document   # sample PDFs
cd .. && docker build -f dockerfiles/Dockerfile -t zaptec-billing-app go
```

| Path | Content |
| --- | --- |
| `go/cmd/zaptecctl/` | command line |
| `go/internal/app/` | collect, invoice, report, check, payments, scheduler |
| `go/internal/billing/` | energy per user and month, prices, VAT, rounding |
| `go/internal/qrbill/` | QR-bill payload, IBAN and reference checks, formatting |
| `go/internal/camt/` | incoming payments from camt.053/054 bank files |
| `go/internal/document/` | invoice and report PDFs, payment part, fonts |
| `go/internal/zaptec/` | Zaptec API client |
| `go/internal/store/` | PostgreSQL schema and queries |
| `go/internal/mail/` | SMTP and dry-run output |
| `go/internal/config/` | environment variables and their checks |
| `go/internal/i18n/` | texts in German, French, Italian, English (`locales/*.json`) |
| `dockerfiles/Dockerfile` | multi-arch image (distroless), build context `go/` |
| `docker-compose/` | `compose.yml`, `.env.example`, `output/`, `logo/` |
| `openshift/` | Kubernetes/OpenShift manifests (kustomize) |
| `.github/workflows/` | `ci.yml`, `release.yml`, `deploy.yml`, `teardown.yml` |
| `ci/gitlab-ci.yml` | GitLab CI alternative |

## License

[MIT](LICENSE) © Ben Schwarz. The bundled Liberation Sans fonts are under
the SIL Open Font License 1.1.
