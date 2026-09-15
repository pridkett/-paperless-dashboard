# paperless-dashboard

A single pane of glass for keeping your [Paperless-NGX](https://docs.paperless-ngx.com/)
documents up to date. Define checks like "a bill from Eversource every month"
or "tax receipts every year, usually filed in July," and the dashboard shows
which periods have documents and which are missing.

## Quick start

```sh
go build -o paperless-dashboard .
cp config.example.toml config.toml   # then edit it
./paperless-dashboard
```

Open http://127.0.0.1:8985 in your browser.

## Configuration

Settings resolve with this precedence (highest wins), and the startup output
warns when a higher-precedence source overrides a lower one:

1. Command-line flags: `--url`, `--token`, `--listen`, `--config`
2. Environment variables: `PAPERLESS_URL`, `PAPERLESS_TOKEN`, `PAPERLESS_DASHBOARD_LISTEN`
3. Config file (`config.toml` by default)
4. Built-in defaults

Checks are defined in the config file as `[[check]]` tables:

```toml
[[check]]
name = "Eversource Bill"         # display name (required)
correspondent = "Eversource"     # Paperless correspondent name
document_type = "Bill"           # Paperless document type name
tags = ["utility"]               # document must carry all of these tags
frequency = "monthly"            # weekly, biweekly, monthly (default),
                                 # quarterly, or yearly
lookback = 12                    # number of past periods to check
grace_days = 15                  # days into the current period before it's "missing"
custom_fields = ["amount"]       # custom field values shown from the newest document

[[check]]
name = "Tax Receipts"
document_type = "Tax"
frequency = "yearly"
expected_month = 7               # normally filed in July; current year stays
grace_days = 14                  # "pending" until July + 14 days has passed

[[check]]
name = "Paycheck"
correspondent = "Acme Corp"
frequency = "biweekly"
week_start = "friday"            # the weekday a period begins on
anchor_date = "2026-01-09"       # optional; pins which 14-day cycle is "on"
```

### Weekly and biweekly cycles

Weekly periods follow the calendar: pick the weekday they start on with
`week_start` (default Monday) and the grid follows.

Biweekly is the harder case. A 14-day cycle has two possible alignments and
nothing in the calendar chooses between them, so the cycle needs an anchor.
There are two ways to get one:

- **Pin it.** Set `anchor_date` to any date falling inside a period you know
  is on-cycle. Best for things like paychecks, where a missed one should show
  up as missing rather than quietly re-aligning the grid.
- **Infer it.** Leave `anchor_date` out and the alignment is derived from the
  documents already filed: each document's week sits on one of the two
  alignments, and whichever holds more of them wins, with the newest document
  breaking a tie. One skipped or late filing therefore cannot shift the grid,
  and a genuinely changed schedule eventually takes over.

Either way, the card says where its cycle came from, so an unexpected grid is
explainable at a glance.

Every period in the lookback window is classified as:

- **ok** — at least one matching document exists in that period
- **missing** — the period passed (or its grace window did) with no document
- **pending** — the current period, still within its grace window

See `config.example.toml` for the full annotated reference.

## API token

Create a token in Paperless-NGX under your user profile (Settings → API
token), then put it in the config file or `PAPERLESS_TOKEN`.

## Sign-in

The dashboard is open to anyone who can reach it unless you configure sign-in
with an OpenID Connect provider such as [Pocket ID](https://pocket-id.org):

```toml
[auth]
public_url = "https://paperless-dashboard.example.com"
issuer = "https://id.example.com"
client_id = "..."
client_secret = "..."            # or OIDC_CLIENT_SECRET
group = "admins"                 # members of this group may sign in
```

Set all five or none. Register `<public_url>/auth/callback` as the callback URL
with the provider, which must include group names in the ID token. The matching
environment variables are `PAPERLESS_DASHBOARD_PUBLIC_URL`, `OIDC_ISSUER`,
`OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET` and `OIDC_GROUP`.

The session cookie needs HTTPS, so run the dashboard behind a reverse proxy.
Sessions last 12 hours and are kept in memory, so a restart signs everyone out.

## Development

```sh
go test ./...
```
