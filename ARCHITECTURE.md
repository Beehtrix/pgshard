# Architecture

pgshard speaks the Postgres wire protocol on both sides. A client connects as
if the proxy were Postgres. For each query the proxy parses the SQL once, then
makes two decisions from the same parsed statement: is this agent allowed to
run it, and which shard owns the data.

## Request flow

```
client
  |  startup (SSL request, version negotiation, options)
  v
internal/protocol   read the startup message, negotiate 3.0
internal/agent      read pgshard.agent_id from the options parameter
  |
  |  Q (simple query)
  v
internal/query      parse with pg_query_go, one AST walk collects the
                    operation, tables, functions and flags
internal/policy     allow or deny for this agent        -> 42501 on deny
internal/router     pick a shard from the shard key     -> 0A000 on reject
  |
  +-- keyed query     -> one shard, bytes forwarded back to the client
  +-- keyless SELECT  -> internal/scatter: fan out, buffer, merge
  |
internal/audit      one JSON line per decision
```

The proxy dials the backend per query. It replays the client's startup message
so the shard sees the same user, database and options, including the agent id.

## Packages

| Package             | Job                                                                 |
| ------------------- | ------------------------------------------------------------------- |
| `cmd/pgshard`       | Entry point. Loads config, wires audit, tracing and the proxy.      |
| `internal/protocol` | Wire format: messages, startup, errors. Knows nothing about shards. |
| `internal/agent`    | Agent identity from startup options.                                |
| `internal/query`    | SQL parsing. One walk collects everything policy and router need.   |
| `internal/policy`   | Per-agent allow rules. Deny by default once any agent is listed.    |
| `internal/router`   | Shard selection and the plan for a statement.                       |
| `internal/scatter`  | Concurrent fan-out, timeout, and merge with ORDER BY and LIMIT.     |
| `internal/audit`    | Decision records, written by one goroutine through a channel.       |
| `internal/proxy`    | Listener, session loop, query handling.                             |
| `internal/config`   | YAML config. Unknown fields are rejected.                           |

`internal/protocol` stays free of pgshard concepts. It does not know what an
agent or a shard is.

## Design decisions

**Real SQL parsing.** `pg_query_go` wraps the actual Postgres parser. The proxy
sees the same tree Postgres would, so a policy check cannot be fooled by a
quirk a hand-written parser would miss.

**Parse once, decide twice.** Policy and routing read the same `query` result.
That keeps them from disagreeing about what a statement touches.

**Policy fails closed.** Only `SELECT`, `INSERT`, `UPDATE` and `DELETE` can be
allowed. A message with more than one statement is rejected. `WITH` is denied
because a CTE name can shadow a real table. Functions must be on a built-in
allowlist. Tables are collected from the whole tree, so a subquery cannot hide
one.

**Identity is attribution, not authentication.** The agent id is a claim sent
by the client. Verifying it needs the proxy to hold its own backend
credentials, which is the same blocker as client authentication.

**Protocol 3.0 only.** A client asking for 3.2 is negotiated down. Accepting 3.2
while implementing none of it would be wrong.

**Fail before sending.** If a shard is down or rejects startup, the client gets
an error and keeps its session. If a shard fails halfway through a result, the
session ends, because the client may already hold part of a response.

**Scatter buffers, then merges.** Every shard runs concurrently under one
timeout. If any shard fails, the siblings are cancelled and the query fails. A
cross-shard `ORDER BY` is merged after each shard has sorted its own rows, and
`LIMIT` cuts the merge. Streaming merge is future work.

**Audit blocks rather than drops.** The audit channel has a fixed capacity. When
it is full, the query path waits. A slow writer slows queries down, and a
record is never lost. The audit line carries the normalized SQL (literals
replaced by placeholders) and a fingerprint. Raw SQL goes only to the debug log,
which is off by default.

**Tracing.** Each query gets a span and each shard step a child span. The query
span is `Ok` for a successful allow and `Error` for a denial, rejection or
execution failure. Its integer `duration_us` matches the JSON audit line. The
scatter merge span covers the combined result and omits the `shard` attribute.
Spans are exported to stdout for now.

## Error codes

| SQLSTATE | Meaning                                                  |
| -------- | -------------------------------------------------------- |
| `42501`  | Policy denied the query                                  |
| `0A000`  | The router does not support this statement shape         |
| `08006`  | A shard is unreachable                                   |
| `57014`  | A shard did not answer within `query_timeout`            |

## Known gaps

These shape most of the design work still to do. The full list is in the README.

- No client or backend authentication
- One backend connection per query, so no multi-statement transactions
- Simple query protocol only, so no prepared statements
- No `BackendKeyData`, so query cancellation does not work
