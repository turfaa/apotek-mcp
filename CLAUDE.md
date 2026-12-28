# apotek-mcp

MCP server and OAuth authorization server for Apotek Aulia Farma's admins.
See README.md for what it does.

- Version control is jj (colocated), not git. Use Conventional Commits.
- Before committing, run `go build ./... && go vet ./... && gofmt -l .` and
  the tests with a throwaway Postgres (see README).
- **This repo is public.** Never commit secrets, real emails, names, salaries
  or account numbers, including in tests and fixtures. Use example.com.
- Security rules that must hold:
  - Take the caller's identity from the connection (`store.Access`), never
    from tool input or request headers.
  - Check the admin role live (`roles.IsAdmin`) on every tool call and every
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
