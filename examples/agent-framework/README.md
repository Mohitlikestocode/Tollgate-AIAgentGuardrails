# A Microsoft Agent Framework agent behind Tollgate

A .NET support agent whose tool calls are checked by Tollgate. The model runs on your machine in
[Ollama](https://ollama.com), so it costs nothing.

```sh
make up && make demo                 # start Tollgate and the demo tools
ollama pull qwen2.5:1.5b-instruct    # once
dotnet run --project examples/agent-framework
```

No model installed? Add `-- --no-model` to make the same kind of calls from code.

The rules start in watch mode, so nothing is blocked until they are enforced:

```sh
go run ./cli/cmd/tg publish -project support -env prod -enforce pii-outbound-email,pii-in-results,refund-limit,no-secrets-from-web
```

(`TG_TOKEN` must hold the admin token from `.env`.)

## How it connects

```
agent  ->  Tollgate gateway  ->  tool server (MCP)
              |
              rules, pulled from the control plane
```

The agent talks MCP to the gateway, not to the tool server. It adds four headers that say which agent it is, signed with
a shared secret (`TollgateIdentity.cs`). A blocked call comes back as an MCP error with the reason, and the model tells
the customer. No tool or prompt has to change.

The shared secret lets its holder claim to be any agent. That is fine for a demo and not enough for production.

## Captured run

A real run against this repo's Docker stack is in [`bench/results/agent-framework.txt`](../../bench/results/agent-framework.txt).
A $100 refund goes through. A $9000 refund is blocked by Tollgate as `PERMISSION_DENIED` because the `refund-limit`
rule caps unapproved refunds at 5000.
