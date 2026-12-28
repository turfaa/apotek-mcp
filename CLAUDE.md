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
  - `activity`: the tool call log. `drug`: the drug tools. `auth`: roles and
    the internal API's guard.
  - Shared: `mcpserver` (the endpoint and `Run`), `vmedis` (client of
    vmedis-proxy-api), `database` (open and migrate), `httpjson`, `config`,
    `telemetry`. `server` wires everything.
  - A new tool goes in its domain's package and is listed in `server.New`.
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
- Every refusal has a test in `internal/server/server_test.go`. Add one with
  each new rule.
- Trace heavy functions with `telemetry.StartSpan` / `telemetry.EndSpan`.
