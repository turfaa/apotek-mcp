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
  choosing read-only or read and write. The browser then comes back to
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
| `apotek.write` | Write tools (none yet) |
| `offline_access` | A refresh token |

A connection sees only the tools its scopes allow.

| Tool | Scope | What it does |
|---|---|---|
| `search_drugs` | `apotek.read` | Search drugs by name or code, or find those out of stock or below their minimum |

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
| `POST /internal/v1/connect/{id}` | `{"decision":"approve","access":"read"\|"read_write"}` or `{"decision":"refuse"}`. Returns `{"redirectTo"}` |
| `GET /internal/v1/connections` | Active connections, plus those ended in the last 30 days |
| `DELETE /internal/v1/connections/{id}` | End a connection |
| `GET /internal/v1/server` | The MCP address to add |

## Running

```sh
cp config/config.example.yaml config/config.yaml
cp config/secret.example.yaml config/secret.yaml   # fill in
go run . -c config/config.yaml -c config/secret.yaml migrate up
go run . -c config/config.yaml -c config/secret.yaml serve
```

## Testing

The end-to-end tests in `internal/server` need a throwaway Postgres. They run
sign-in, tokens and tool calls against fakes of vmedis-proxy-api and of the
metadata documents, including every refusal:
- a staff account
- an admin demoted while connected
- an ended connection
- a reused code
- a reused refresh token
- a wrong return address or client host
- a wrong audience
- a read-only connection
- missing PKCE
- a replayed JWT ID

```sh
podman run -d --name apotek-mcp-test-pg -e POSTGRES_PASSWORD=test -e POSTGRES_DB=mcp -p 55433:5432 postgres:18
TEST_DATABASE_URL='postgres://postgres:test@localhost:55433/mcp?sslmode=disable' go test -race ./...
```

## License

GPL-3.0.
