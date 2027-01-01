# apotek-mcp

MCP server and OAuth authorization server for Apotek Aulia Farma's admins.
See README.md for what it does.

- Version control is jj (colocated), not git. Use Conventional Commits.
- Before committing, run `go build ./... && go vet ./... && gofmt -l .` and
  the tests with a throwaway Postgres (see README).
- Packages under `internal/` are split by domain, not by layer. A domain keeps
  its own models, SQL, handlers and tools (`models.go`, `db.go`, `handler.go`,
  `tool.go`); don't add a shared package for one layer.
  - `connection`: connect requests, connections, their tokens and scopes, and
    the dashboard's endpoints. Tokens live here because a grant and its tokens
    are saved in one transaction.
  - `oauth`: the authorization server, on top of `connection`. `connection`
    never imports it.
  - `activity`: the tool call log and recent writes (FR-8). `auth`: roles and
    the internal API's guard.
  - `approval`: actions that need an admin's approval in the dashboard, their
    store, the dashboard's endpoints and `Add`, which turns an `Action` into
    a tool.
  - Tools, by domain: `drug`, `sale`, `procurement`, `debt`, `employee`,
    `salary`, `journal`, `system`, `explorer` (Riset Vmedis).
  - Shared: `mcpserver` (the endpoint, `Run`, `ReadTool`, the GET-only
    `Backend`, paging and periods), `vmedis` and `hris` (clients of
    vmedis-proxy-api and apotek-hris, plus vmedis' display tables), `database`
    (open and migrate), `httpjson`, `config`, `telemetry`. `server` wires
    everything. `fakebackend` fakes both backends for tests, checked against
    their OpenAPI specs.
  - A new tool goes in its domain's package and is listed in `server.Tools`,
    its endpoints in `server.Endpoints`, and its calls in `toolCases` in
    `internal/server/server_test.go`.
- **This repo is public.** Never commit secrets, real emails, names, salaries
  or account numbers, including in tests and fixtures. Use example.com.
- Security rules that must hold:
  - Take the caller's identity from the connection (`connection.Access`), never
    from tool input or request headers.
  - Check the admin role live (`auth.IsAdmin`) on every tool call and every
    internal API request. If it can't be checked, refuse.
  - Never log tokens, codes, the internal secret or request bodies.
  - Fetch client metadata documents only from the allowlisted hosts, without
    redirects (`internal/oauth/clients.go`).
  - Expose only the OAuth routes listed in `internal/oauth/provider.go`
    `routes`.
  - New tools go through `mcpserver.Run`, which handles scope, rate limit,
    the role check and logging.
  - Read tools only GET (`mcpserver.Backend` has nothing else). Only write
    tools and approved actions get a `Writer` (`vmedis.NewWriter`,
    `hris.NewWriter`). The one exception: `call_vmedis` POSTs to the proxy's
    explorer read endpoint, through `vmedis.Explorer`, which can POST
    nowhere else.
  - Riset Vmedis tools (`Tool.Explore`) need `apotek.explore` and
    `explorer_tools` (`explorer_write_tools` for `request_vmedis_call`).
    Their inputs implement `mcpserver.InputLogger`, so the activity log keeps
    only parameter names, never values, and a decision's log line only its
    status. They are `PayrollData` (vmedis answers can hold any data), and
    their `params` keep numbers exact (`explorer.Params`, `json.Number`).
  - Write tools are `mcpserver.WriteTool`s, off unless `write_tools`. Anything
    that moves money, changes a bank account, deletes or cancels is an
    `approval.Action`: its `Check` fetches the details shown to the admin and
    its `Execute` runs only after approval. No tool may approve.
  - Never return a bank file to an assistant, or store it.
  - Salary, bonus, journal and bank data need `Tool.Payroll`, or are left out
    with `Caller.OmitPayroll` when `!caller.Payroll`.
  - Decode backend responses into structs holding only the fields a tool
    returns. Read v2 display tables with `vmedis.Columns`, which fail closed
    on an unknown header; mark patient names `Patient` and secrets `Secret`.
- Every refusal has a test in `internal/server/server_test.go`. Add one with
  each new rule.
- Trace heavy functions with `telemetry.StartSpan` / `telemetry.EndSpan`.
