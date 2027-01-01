# apotek-mcp

The MCP server of Apotek Aulia Farma. It lets the pharmacy's admins use
pharmacy data from their AI assistants: Claude (web, desktop, mobile),
Claude Code and ChatGPT.

- **MCP** over Streamable HTTP, stateless, at `https://mcp.auliafarma.co.id/mcp`
  ([official Go SDK](https://github.com/modelcontextprotocol/go-sdk)).
- **OAuth 2.1 authorization server** built on
  [go-oidc](https://github.com/luikyv/go-oidc). It supports:
  - the authorization code flow, with S256 PKCE required
  - [Client ID Metadata Documents](https://datatracker.ietf.org/doc/draft-ietf-oauth-client-id-metadata-document/)
  - `iss` in authorization responses (RFC 9207)
  - resource indicators (RFC 8707)
  - opaque access tokens and rotating refresh tokens, stored only as SHA-256 hashes
  - single-use JWT IDs, checked across replicas in Postgres (`used_jtis`), for
    any flow that takes a client-signed JWT. None is enabled today.
- **Sign-in on the dashboard.** The authorization endpoint sends the browser to
  the dashboard's `/assistant/connect` page. A signed-in admin approves there,
  choosing read-only or read and write, and whether to include salary,
  journal and bank data. The browser then comes back to
  `/authorize/{request}` to finish.

## Who can connect

Only admins can connect an assistant. The admin role is checked live with
vmedis-proxy-api when a connection is approved, on every tool call, and on
every request from the dashboard. An admin who is demoted is refused within
a minute (vmedis-proxy-api caches roles for one minute). Ending a connection
on the dashboard stops its tokens at once.

A connect request can only be finished in the browser that started it
(a cookie set by `/authorize`), and only with the one-time secret that the
deciding admin's browser receives from the dashboard. Knowing a request's ID,
which appears in the connect page's address, is not enough to collect the
code. `/authorize` and `/token` are rate limited per IP. Their answers are
never cached.

Clients are not registered. A client is identified by its metadata document,
which is fetched only from `claude.ai` or `chatgpt.com`:
- over https
- without following redirects
- within 5 seconds and 16 KiB

Only these return addresses are kept from a document
(`internal/oauth/clients.go`):

| Assistant | Return address |
|---|---|
| Claude | `https://claude.ai/api/mcp/auth_callback` |
| Claude Code | `http://localhost:<port>/callback`, `http://127.0.0.1:<port>/callback` |
| ChatGPT | `https://chatgpt.com/connector_platform_oauth_redirect` |

## Scopes and tools

| Scope | Grants |
|---|---|
| `apotek.read` | Read tools |
| `apotek.write` | Write tools, and requests for actions that need approval |
| `apotek.payroll` | Salary, bonus, financial journal and bank account data, with either access level. Granted only if the client asked for it, and only when the admin ticks "Sertakan gaji, jurnal, dan rekening bank" |
| `apotek.explore` | Riset Vmedis: looking up Vmedis' pages and calling its endpoints, with real data of any kind. Granted only if the client asked for it, and only when the admin ticks "Sertakan Riset Vmedis" |
| `offline_access` | A refresh token |

A connection sees only the tools its scopes allow. Payroll data also needs
`payroll_tools: true` in the configuration. Without both, payroll tools
aren't offered, and other tools leave those fields out and name them in
`omitted`.

Read tools (all GET only, against vmedis-proxy-api and apotek-hris):

| Area | Tools |
|---|---|
| Stock and prices | `search_drugs`, `get_drug_history`, `get_stock_opnames` |
| Sales and shifts | `get_sales_statistics`, `get_sold_drugs`, `find_sales_invoices`, `find_sales_returns`, `get_shifts` |
| Purchasing | `get_reorder_recommendations`, `find_purchase_orders`, `find_purchase_invoices`, `get_suppliers`, `get_invoice_calculators`, `find_rejected_drugs` |
| Debts and bank | `get_supplier_debts` (live), `get_payment_files`, `get_bank_accounts` (payroll) |
| Employees | `get_employees`, `get_attendance`, `get_work_logs`, `get_ed_sales` |
| Salary | `get_salary` (payroll), `get_salary_snapshots` (payroll), `get_leave_conversions` (payroll) |
| Accounting | `search_journals`, `get_journal` (both live; payroll unless `journals_need_payroll: false`) |
| System | `get_sync_status`, `get_vmedis_tokens` |

Left out without `apotek.payroll`: suppliers' `bankAccountNumber`, bank
accounts in supplier debts and payment files, `shiftFee` in employees and
work logs, and bonus amounts and rates in ED sales. Patient names are left
out unless a call sets `includePatientNames`. Vmedis session tokens and bank
files are never returned. PDFs are dashboard links.

Write tools need `write_tools: true`, and the actions that need approval
`approval_tools: true` as well. Both are off by default: a read and write
connection sees none of them until they are switched on. Salary writes,
bank accounts and `shiftFee` also need `apotek.payroll`.

| Area | Write tools |
|---|---|
| Purchasing | `get_purchase_order_options` (read), `create_purchase_order`, `refresh_purchase_order_items` (live), `record_rejected_drug`, `update_rejected_drug` |
| Employees | `create_employee` (payroll), `update_employee`, `set_attendance`, `create_attendance_type`, `set_attendance_quota`, `create_work_type`, `create_work_log`, `record_ed_sales`, `change_ed_sale_recipient` |
| Salary (payroll) | `add_salary_component`, `add_salary_extra_info`, `convert_leave`, `create_salary_snapshot` |
| System | `run_sync` (live), `refresh_vmedis_tokens` (live) |

The same write repeated on the same connection within 2 minutes returns the
first result instead of running again, unless the call sets
`allowDuplicate` (FR-8). A write the backend didn't confirm (a timeout or a
5xx) is reported as possibly made, and is not retried.

Actions that need approval: `cancel_purchase_order`,
`create_debt_payment_file`, `set_bank_account` (payroll),
`create_salary_transfer_file` (payroll), `post_salary_journal` (payroll) and
`delete_record`. They change nothing: they store the request, with details
the server fetched, and return a dashboard link. Only the admin who asked
can approve it, once, within 15 minutes, while the connection lasts. On
approval the server fetches the details again and refuses if they changed,
then runs the stored request, using the approval ID as the idempotency key
where the backend takes one. A bank file goes to the admin's browser only.
No tool approves; `get_approval_status` reports the outcome.

Riset Vmedis (`internal/explorer`) needs `apotek.explore` and
`explorer_tools: true`; both are off by default. `explore_vmedis` lists the
v2 pages of Vmedis' menu and the endpoints a page's code calls, with their
class (read or needs approval, decided by vmedis-proxy-api), and
`call_vmedis` runs an endpoint classed read, live and once, answering with
real values, a summary of every field, and the rows cut to `maxRows` (20,
at most 200). Both count as live reads (10 a minute). `request_vmedis_call`
also needs `apotek.write`, `approval_tools` and `explorer_write_tools`: it
asks for one call to any endpoint, which runs once after the admin who
asked approves it; an outcome Vmedis didn't confirm says to check in Vmedis,
with a link to the page. The server sets `a`, `login_a`, `reg`, `uid` and
`login_uid`; parameters holding any of them, at any depth, are refused.
The activity log keeps only the names of the parameters, and errors
without their message. `vmedis.Explorer` is the only client that POSTs on
a read: to the explorer's read endpoint, and nowhere else.

`internal/server/endpoints.go` lists every backend endpoint with the tools
that use it, or why none does; a test fails when a backend adds one.

Every tool call:
- is rate limited to 60 a minute per connection, and 10 for live Vmedis reads;
- runs as the connection's admin;
- is logged in `tool_calls`, with standalone long digit runs (account numbers) masked. Reads are kept for
  90 days and writes for a year.

## Listeners

| Port | Serves | Reached from |
|---|---|---|
| 8080 | `/mcp`, OAuth (`/authorize`, `/token`), `/.well-known/oauth-authorization-server`, `/.well-known/oauth-protected-resource/mcp`, `/health` | the internet, through the tunnel |
| 8081 | `/internal/v1/*` for the dashboard, `/health` | the cluster only; every request needs `X-Internal-Secret` |

The dashboard proxies `/api/assistant/*` to `/internal/v1/*`. It sets
`X-Email` and `X-Name` from its session.

| Endpoint | Does |
|---|---|
| `GET /internal/v1/connect/{id}` | A pending connect request: client, verified host, return address, account |
| `POST /internal/v1/connect/{id}` | `{"decision":"approve","access":"read"\|"read_write","payroll":bool}` or `{"decision":"refuse"}`. `payroll` is refused unless the request's `payrollOffered`. Returns `{"redirectTo"}` |
| `GET /internal/v1/connections` | Active connections, plus those ended in the last 30 days |
| `DELETE /internal/v1/connections/{id}` | End a connection |
| `GET /internal/v1/server` | The MCP address to add |
| `GET /internal/v1/approvals` | Pending approvals, plus those of the last 30 days |
| `GET /internal/v1/approvals/{id}` | One approval, with its details fetched again (`changed`, `canDecide`) |
| `POST /internal/v1/approvals/{id}/approve` | Run it. Returns `{"approval","file"?}`; a file is only ever here |
| `POST /internal/v1/approvals/{id}/reject` | Refuse it |
| `GET /internal/v1/activity?limit=` | Recent tool calls and decisions |

## Running

```sh
cp config/config.example.yaml config/config.yaml
cp config/secret.example.yaml config/secret.yaml   # fill in
go run . -c config/config.yaml -c config/secret.yaml migrate up
go run . -c config/config.yaml -c config/secret.yaml serve
```

## Testing

The end-to-end tests in `internal/server` need a throwaway Postgres. They run
sign-in, tokens and tool calls against fakes of vmedis-proxy-api, apotek-hris
and the metadata documents. The fakes (`internal/fakebackend`) check every
request and response against the backends' OpenAPI specs, fail on any
request from a tool that isn't a GET, and plant values in payroll and
patient fields: `TestPayrollNeverLeaks` calls every tool in every mode and
searches the results for them. `scripts/update-specs.sh` refreshes the
specs; CI runs it first. The tests include every refusal:
- a staff account
- an admin demoted while connected
- an ended connection
- a reused code
- a reused refresh token
- a wrong return address or client host
- a wrong audience
- a read-only connection
- payroll tools without `apotek.payroll`, or with payroll data switched off
- the payroll permission granted when the client didn't ask for it
- missing PKCE
- a replayed JWT ID

```sh
podman run -d --name apotek-mcp-test-pg -e POSTGRES_PASSWORD=test -e POSTGRES_DB=mcp -p 55433:5432 postgres:18
TEST_DATABASE_URL='postgres://postgres:test@localhost:55433/mcp?sslmode=disable' go test -race ./...
```

## License

GPL-3.0.
