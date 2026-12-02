# The gateway

The gateway is an MCP proxy. Point an agent's MCP server URL at it and the agent needs no code change.

```
agent  ->  https://gateway/mcp/<server-name>  ->  your tool server
```

The server name is a key in the gateway's config. The gateway speaks MCP over Streamable HTTP.

## What it does

- **`tools/call`:** checks the arguments against the rules before the call reaches the tool server. A denied call
  gets a JSON-RPC error and the tool server never sees it. A call that needs redaction is rewritten first.
- **Answers:** scans everything the tool server sends back for the call, as JSON or as a stream: results, errors, lists of
  messages, and requests or notifications the server sends on the stream. This is where an instruction hidden in a web
  page or a customer record would arrive. An answer that cannot be read or checked is blocked, not passed on. A server
  message that breaks a deny rule is dropped from the stream.
- **Everything else** (`initialize`, `tools/list`, notifications) passes through unchanged.
- **Decisions:** every check is reported to the relay, in a queue that never makes an agent wait. If the queue
  fills, the oldest events are dropped and counted on `/healthz`.

A blocked call looks like this to the agent:

```json
{"jsonrpc":"2.0","id":1,"error":{"code":-32001,"message":"Blocked by Tollgate: PERMISSION_DENIED",
 "data":{"reason":"PERMISSION_DENIED","rules":["refund-limit"],"source":"tollgate"}}}
```

`-32001` means a rule denied it. `-32002` means a rule wants a human to approve it. `data.reason` is one of the
fixed reason codes.

## Who is calling

In Lite mode the caller names itself and signs the claim, with a timestamp, using a secret shared with the gateway:

```
X-Tollgate-Agent:     agent-7
X-Tollgate-Groups:    support-agents,finance
X-Tollgate-Timestamp: 1767312000
X-Tollgate-Signature: hex(HMAC-SHA256(secret, canonical text))
```

The canonical text puts each part after its length, so no choice of names can make two identities look alike. The
timestamp must be within 60 seconds of the gateway's clock, which limits replay of a captured request to that window.
Names cannot contain control characters or commas. Go callers can use `gateway.SignRequest`.

**What this does not give you.** Every agent that holds the shared secret can sign for any agent id and any groups. Treat
the secret as the power to be any agent: per-agent budgets and group permissions are only as strong as who holds it.
Per-agent keys or OIDC workload identity replace this in Phase 2. A captured request can also be replayed inside the
60 second window.

The gateway removes these headers, and any `Authorization` header from the agent, before it talks to the tool server. It
adds the tool server's own headers from its config. It does not follow redirects, so those headers never go elsewhere.

## Messages are read one way

Go's JSON decoder matches field names without regard to case and keeps the last of two equal keys. Most tool servers do
neither. If the gateway and the tool server read one message differently, a call could be checked as one tool and run as
another. So the gateway refuses (400) any message with a repeated key, two keys that differ only by case, a known field
(`method`, `params`, `name`, `arguments` and so on) in the wrong case, extra data after the message, or nesting deeper
than 64 levels. A `tools/call` that passes is rebuilt from the checked data. The original bytes are never forwarded.

## Configuration

Secrets come from the environment. The rest comes from a JSON file named by `TG_GATEWAY_CONFIG`.

| Setting | Where | Meaning |
|---|---|---|
| `TG_SDK_KEY` | env | The SDK key of the environment this gateway guards. |
| `TG_AGENT_SECRET` | env | The secret agents sign with. At least 32 characters. |
| `listen` | file | Address to listen on. |
| `relayUrl`, `tenantId`, `environmentId` | file | Where bundles come from, and which tenant and environment they must be for. |
| `publicKeyFile` | file | The compiler's public key, pinned. |
| `cachePath` | file | Where the last good bundle is kept. |
| `allowWithoutBundle` | file | Pass calls before the first bundle arrives. Default false. |
| `allowServerStream` | file | Let the tool server's own GET stream through, unscanned. Default false. |
| `servers.<name>.url` | file | The tool server. |
| `servers.<name>.headers` | file | Headers the gateway adds, such as the tool server's API key. |
| `servers.<name>.toolGroups` | file | Tool name to groups, for Cedar rules such as "destructive tools". |
| `servers.<name>.toolCosts` | file | Cost of one call, for spend budgets. |

## Limits and choices

- A request over 1 MB is refused. A tool answer over 8 MB is refused rather than passed on unchecked.
- A batch that contains a `tools/call` is refused. Send each call on its own.
- `GET` (the tool server's own stream) answers 405, because messages on it cannot be checked. `allowServerStream`
  turns it on, unscanned, if you need it.
- If a check cannot run, the rule's `failureMode` decides. If the checker itself crashes, the call is blocked.
- Until the gateway has received its first bundle it answers 503 and passes nothing. Set `allowWithoutBundle` in the
  config only if you want a gateway that guards nothing until rules arrive.
- `tools/list` is not filtered yet.
