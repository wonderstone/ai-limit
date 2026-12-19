# API credit display

The main widget shows each provider’s promotional balance, purchased balance,
expiry, and time since the last successful read. A failed refresh can leave
the previous balance on screen with a warning. Unknown amounts appear as
`Unknown`. Expiry dates use the Mac’s local timezone. Subscription usage has
its own section. Exact observation timestamps, account IDs, binding details,
and totals are available in `api-credit/v1`.

## Local account binding and consent

`~/.config/ai-limit/api-credit-profiles.json` contains identity labels only.
`XDG_CONFIG_HOME` changes the config root. Profile names must match the local
browser label exactly, for example `Chrome/Default`.

```json
{
  "openai": {
    "profile": "Chrome/Default",
    "organization_id": "org-example",
    "organization_name": "Example organization",
    "reuse_platform_session": true
  },
  "claude": {
    "profile": "Chrome/Default",
    "organization_id": "example-organization-uuid",
    "organization_name": "Example API organization"
  },
  "google": {
    "profile": "Chrome/Default",
    "organization_id": "ABCDEF-GHIJKL-MNOPQR",
    "organization_name": "My Billing Account",
    "reuse_platform_session": true
  }
}
```

Enable `reuse_platform_session` only with the user's authorization. It defaults
to false; revoking it changes the cache identity and immediately returns
unknown rather than reusing a prior balance. No credentials belong in this file.

## OpenAI Platform

The authorized reader opens the selected profile's existing LevelDB files in
read-only mode. It follows CURRENT/manifest live tables and current logs, reads
only the exact `https://platform.openai.com` keys `oai-auth:onboard` and
`oai/activeOrg`, and honors newer deletion records. It never copies a browser
profile, launches a browser, scrapes pages in the background, or writes tokens.

The existing access token is exchanged at
`https://api.openai.com/v1/dashboard/onboarding/login` using the Platform's
observed `{"app":"api"}` payload. The returned session key stays in memory.
The configured organization must match both the browser's active organization
and server-confirmed membership. Then a GET to
`https://api.openai.com/v1/dashboard/billing/credit_grants` includes that exact
organization header. Redirects are refused. No model/inference endpoint is used.

`total_paid_available` supplies purchased balance; the difference from the
explicit `total_available` supplies promotional balance. Known subscription
promotional grants supply expiry. If their remaining amounts do not account
for the promotional aggregate, expiry remains unknown rather than guessing
about an unclassified grant program. Future/scheduled and inactive grants are
not treated as active spendable grants. A missing or expired Platform session
requires signing in through the browser; the reader never refreshes or stores
refresh tokens itself.

## Google AI Studio developer grants

Add a `google` binding using the exact Chrome profile, the Cloud Billing
account ID as `organization_id` (such as `ABCDEF-GHIJKL-MNOPQR`),
and `reuse_platform_session: true`. The selected profile must be signed in to
Google Developer Program. The collector uses the read-only Benefits operation
and reports only applied monthly Cloud grants matching that billing account.
It excludes expired grants. The widget shows the earliest expiry among grants
with a positive balance. AI Studio can include other types of Google Cloud
credits, so the widget and API identify this narrower source.

AI Studio's prepaid wallet is separate. This source does not report a purchased
balance or a combined total. Both fields remain unknown.

## Claude Console

The exact selected browser profile and organization are enforced. Purchased
balance follows the Console's purchased-only figure from immutable chunk
`0ceool7nuv-pz.js`, with its active-tranche filter from `1167hl3e6f4nb.js`
(verified 2026-10-30). The calculation uses active, same-currency paid and
promotional tranches and the Console's one-minor-unit-per-tranche rounding
allowance. A rounding residue does not become purchased credit. Missing or
malformed inputs remain unknown.

## Refresh and resource bounds

The existing widget timer runs every 60 seconds. Successful API snapshots are
cached for 300 seconds, with three cache entries and bounded single-flight reads.
Failures back off for 60, 120, 240, 480, then at most 900 seconds. Manual refresh
bypasses the cache and retry delay and coalesces with an active refresh.
`observed_at`, `checked_at` and the provider's `source_updated_at` are distinct;
the latter remains unknown unless the provider supplies it.

Platform storage reads allow at most 64 active data files, 64 MiB total input,
250,000 records, 64 KiB target values, and 16 MiB decompressed blocks. HTTP
responses are capped at 1 MiB. Files changed during a read fail closed. See `go-core/internal/crypto/LICENSE.ccl` for the CCL license notice.

## Native cache bridge

The signed AppKit application supplies scoped sessions to its bundled Go
collector through a private pipe. Only projected quota data is written to
`~/.ai-limit-menubar-cache.json`. The three API-credit records are written
under `api_credits_v1`, with the legacy Claude projection under
`claude.api_credit`. The cache keeps per-record observation and check times.

## Claude cloud-session promotion

Claude cloud-session credits are displayed separately beneath Claude's
subscription windows, with their own remaining/granted amount and local expiry.
They are not API promotional credits or usage-credit spending balance. The
existing claude.ai usage response supplies the observed `iguana_necktie` bucket
(`remaining_dollars`, `limit_dollars`, `resets_at`); this field/amount/expiry was
matched to the cloud-session panel on 2026-10-30. No additional endpoint or poll
is added. Absent grants add no row; malformed values stay unknown; expired or
locked grants are not shown as spendable. The JSON API exposes the normalized
value as `cloud_session_credits` under Claude.

Cloud-credit JSON is a snapshot: consumers caching it must re-evaluate
`expires_at`. `spendable` is false for locked/expired/unknown or exhausted
credit. Locked credit has `remaining: null`; `reported_remaining` preserves
the provider's raw amount for diagnostics without claiming it is usable.

## Sync the figures displayed on the official page

Choose **Sync website readings…** in the menu bar to open the local setup
page. On the bound Chrome profile, refresh the official Grok Usage or OpenAI
Billing overview, click the saved **Copy quota** bookmark and choose **Import
copied website reading** in ai-limit. Importing opts that provider into page
snapshots on this Mac. The bookmark supports the English pages and reads the
visible usage or balance text. Only confirmed local imports change the files.
The local API remains read-only.

Grok supplies the weekly percentage used and the reset instant. ai-limit derives
the remaining percentage and stops showing that allowance once the week ends.
OpenAI supplies the displayed USD total and, when shown, the next expiration
date. Promotional and purchased breakdowns stay unknown for this source.
Both consumers preserve the page observation time across refreshes. To update
the values, repeat the copy and import steps after refreshing the official page.
Local files are stored under the ai-limit configuration directory as
`page-grok.json` and `page-openai.json`. Removing the corresponding file
restores the previous collector on the next read.

### Refresh from the menu bar

The installed app opens Grok Usage and OpenAI Billing in their bound Chrome profiles
on a manual refresh when a matching website snapshot exists. Load the bundled
`browser/page-refresh` extension once in each profile. Automatic timer ticks
continue to display the latest verified reading without opening tabs. The local
quota API shares those readings.

The extension reads rendered labels on the two allowlisted pages. A one-time
request, the existing account binding and the extension origin are checked by
a temporary loopback receiver on port 17656. Each click has a 30-second budget.
An unavailable page or extension leaves the previous observation time intact.
The other providers use their existing collectors.
