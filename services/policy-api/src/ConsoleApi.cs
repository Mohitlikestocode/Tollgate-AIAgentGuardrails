using System.Text;
using System.Text.Json;
using System.Text.Json.Nodes;
using Microsoft.AspNetCore.Http.HttpResults;

namespace Tollgate.PolicyApi;

/// <summary>
/// The routes the console calls (web/src/api/client.ts). Shapes follow web/src/lib/types.ts exactly, so the console needs no change.
/// Environments are named by dev, staging or prod and cover every project. Where there is no data source yet the answer says so honestly:
/// only the built-in admin in the member list (people live in the sign-in service), and a preview that cannot replay traffic because calls are not stored.
/// </summary>
public static class ConsoleApi
{
    private const int MaxStreams = 200; // a chosen limit, not a measured one
    private static int _openStreams;

    private static readonly JsonSerializerOptions Web = new(JsonSerializerDefaults.Web);

    public static string Humanize(string key)
    {
        var words = key.Replace('-', ' ').Replace('_', ' ').Trim();
        return words.Length == 0 ? key : char.ToUpperInvariant(words[0]) + words[1..];
    }

    private static string UiType(string type) => type switch
    {
        "classifier_rule" => "prompt_injection",
        "tool_permission" or "budget" or "content_rule" => type,
        _ => "content_rule",
    };

    private static (string Label, string Unit, double Scale) Metric(string metric) => metric switch
    {
        "block_rate_delta" => ("Extra requests blocked", "pt", 100),
        "p99_latency_ms_delta" => ("Slowdown added", "ms", 1),
        "task_success_delta" => ("Tasks completed", "pt", 100),
        _ => (Humanize(metric), "", 1),
    };

    /// <summary>The rollout as the console shows it: gates in plain units, the cohort as 10,000 buckets.</summary>
    public static object RolloutDto(Rollout r, IReadOnlyList<GateResultRow> results)
    {
        var gates = r.Gates.Select(g =>
        {
            var (label, unit, scale) = Metric(g.Metric);
            var found = results.FirstOrDefault(x => x.Metric == g.Metric);
            var limit = g.Max ?? g.Min ?? 0;
            return new
            {
                metric = g.Metric, label,
                value = found?.Value is { } v ? Math.Round(v * scale, 3) : (double?)null,
                limit = Math.Round(limit * scale, 3), unit, direction = g.Max is not null ? "max" : "min",
                // A gate with no data is waiting. It is never a pass.
                status = found?.Status ?? "waiting",
            };
        }).ToList();
        return new
        {
            id = r.Id, env = r.Environment, policyKey = r.Key, title = Humanize(r.Key),
            summary = $"Version {r.ToVersion} of {r.Key}" + (r.FromVersion is { } f ? $", replacing version {f}." : "."),
            fromVersion = r.FromVersion ?? 0, toVersion = r.ToVersion, status = r.Status,
            steps = r.Steps.Select(s => s == "shadow" ? (object)"shadow" : int.Parse(s)).ToList(),
            stepIndex = r.StepIndex, generation = r.Generation, startedAt = r.StartedAt, updatedAt = r.UpdatedAt, author = r.Author,
            nextStepEta = r.Status == "canary" ? r.StepStartedAt.AddSeconds(r.MinDurationSeconds) : (DateTimeOffset?)null,
            gates, agentsTotal = 10000, agentsOnNew = r.Percent * 100,
        };
    }

    private static async Task<object> Dto(RolloutEngine engine, Rollout r, CancellationToken ct) =>
        RolloutDto(r, await engine.GateResultsAsync(Db.DefaultTenant, r.Id, ct));

    private static object PolicyDto(PolicyView p) => new
    {
        // The first group is what the console reads. The second keeps what the tg command already reads.
        key = p.Key, title = Humanize(p.Key), description = $"{Humanize(p.Type.Replace('_', ' '))} in project {p.Project}.",
        type = UiType(p.Type), failureMode = p.FailureMode, activeVersion = p.ActiveVersion,
        activeRolloutId = p.ActiveRolloutId, firesLast7d = p.FiresLast7d,
        versions = p.Versions.Select(v => new { version = v.Version, author = v.Author, createdAt = v.CreatedAt, hash = v.Hash, note = "", spec = v.Spec }).ToList(),
        project = p.Project, latestVersion = p.LatestVersion, updatedAt = p.UpdatedAt,
    };

    private static string Env(HttpContext ctx)
    {
        var env = ctx.Request.Query["env"].ToString();
        if (env is not ("dev" or "staging" or "prod"))
            throw new UserError("INVALID_REQUEST", "Add ?env=dev, ?env=staging or ?env=prod.");
        return env;
    }

    private static Guid ParseId(string s) =>
        Guid.TryParse(s, out var id) ? id : throw new UserError("NOT_FOUND", "There is no such rollout.", 404);

    public static void MapConsoleApi(this RouteGroupBuilder v1)
    {
        // ---------------------------------------------------------------- policies
        v1.MapGet("/policies", async (HttpContext ctx, ConsoleStore store, CancellationToken ct) =>
        {
            var env = ctx.Request.Query["env"].ToString();
            var rows = await store.PoliciesAsync(Db.DefaultTenant, env.Length == 0 ? null : env, null, ct);
            return Results.Ok(new { items = rows.Select(PolicyDto) });
        });

        v1.MapGet("/policies/{key}", async (string key, HttpContext ctx, ConsoleStore store, CancellationToken ct) =>
        {
            var env = ctx.Request.Query["env"].ToString();
            var rows = await store.PoliciesAsync(Db.DefaultTenant, env.Length == 0 ? "prod" : env, key, ct);
            return rows.FirstOrDefault() is { } p ? Results.Ok(PolicyDto(p)) : Results.Json(new { code = "NOT_FOUND", message = $"There is no rule called '{key}'.", request_id = ctx.TraceIdentifier }, statusCode: 404);
        });

        // POST /v1/policies/{key}:validate and :preview
        v1.MapPost("/policies/{keyAction}", async (string keyAction, HttpContext ctx, ICompiler compiler, CancellationToken ct) =>
        {
            var colon = keyAction.LastIndexOf(':');
            if (colon < 0) throw new UserError("NOT_FOUND", "Use /v1/policies/{key}:validate or :preview.", 404);
            var action = keyAction[(colon + 1)..];
            using var reader = new StreamReader(ctx.Request.Body, Encoding.UTF8);
            using var body = JsonDocument.Parse(await reader.ReadToEndAsync(ct));
            if (!body.RootElement.TryGetProperty("spec", out var spec) || spec.ValueKind != JsonValueKind.String)
                throw new UserError("INVALID_REQUEST", "Send a JSON body like {\"spec\": \"<policy YAML>\"}.");
            switch (action)
            {
                case "validate":
                    var check = await compiler.CheckAsync(spec.GetString()!, ct);
                    return Results.Ok(new { ok = check.Valid, issues = check.Issues.Select(i => new { line = i.Line, severity = i.Severity, message = i.Message }) });
                case "preview":
                    // Calls are not stored, only decisions about them, so a change cannot be replayed against last week's traffic yet.
                    // TODO(phase-2b): keep a sample of redacted calls so a preview can run on them.
                    return Results.Ok(new { evaluated = 0, wouldBlock = 0, wouldRedact = 0, newlyBlockedAgents = Array.Empty<string>() });
                default:
                    throw new UserError("NOT_FOUND", "Use :validate or :preview.", 404);
            }
        });

        // ---------------------------------------------------------------- rollouts
        v1.MapGet("/rollouts", async (HttpContext ctx, RolloutEngine engine, CancellationToken ct) =>
        {
            var rows = await engine.ListAsync(Db.DefaultTenant, Env(ctx), false, ct);
            var items = new List<object>();
            foreach (var r in rows) items.Add(await Dto(engine, r, ct));
            return Results.Ok(new { items });
        });

        v1.MapGet("/rollouts/{id}", async (string id, RolloutEngine engine, CancellationToken ct) =>
            await engine.GetAsync(Db.DefaultTenant, ParseId(id), ct) is { } r
                ? Results.Ok(await Dto(engine, r, ct))
                : throw new UserError("NOT_FOUND", "There is no such rollout.", 404));

        v1.MapGet("/rollouts/{id}/events", async (string id, RolloutEngine engine, CancellationToken ct) =>
        {
            var rows = await engine.EventsAsync(Db.DefaultTenant, ParseId(id), ct);
            return Results.Ok(new
            {
                items = rows.Select(e => new
                {
                    id = e.Id.ToString(), ts = e.Time, actor = e.Actor, message = e.Message,
                    kind = e.Kind == "promoted" ? "step_advanced" : e.Kind, // the console has one kind for "moved on"
                }),
            });
        });

        v1.MapGet("/rollouts/{id}/disagreements", async (string id, RolloutEngine engine, CancellationToken ct) =>
        {
            var r = await engine.GetAsync(Db.DefaultTenant, ParseId(id), ct) ?? throw new UserError("NOT_FOUND", "There is no such rollout.", 404);
            var rows = await engine.DisagreementsAsync(Db.DefaultTenant, r, 100, ct);
            return Results.Ok(new
            {
                items = rows.Select(d => new
                {
                    id = d.Id.ToString(), ts = d.Time, agent = d.Agent, tool = d.Tool, what = $"{d.Tool}, checking the {(d.Phase == "request" ? "request" : "answer")}",
                    oldDecision = d.OldOutcome, newDecision = d.NewOutcome,
                }),
            });
        });

        v1.MapGet("/rollouts/{id}/impact", async (string id, RolloutEngine engine, CancellationToken ct) =>
        {
            var r = await engine.GetAsync(Db.DefaultTenant, ParseId(id), ct) ?? throw new UserError("NOT_FOUND", "There is no such rollout.", 404);
            var s = await engine.ImpactAsync(Db.DefaultTenant, r, ct: ct);
            return Results.Ok(new
            {
                compared = s.Compared, changed = s.Changed, newlyBlocked = s.NewlyBlocked, newlyAllowed = s.NewlyAllowed, otherChanges = s.OtherChanges,
                groups = s.Groups.Select(g => new { agent = g.Agent, tool = g.Tool, phase = g.Phase, oldDecision = g.OldOutcome, newDecision = g.NewOutcome, calls = g.Calls }),
            });
        });

        v1.MapPost("/rollouts", async (HttpContext ctx, RolloutEngine engine, Db db, CancellationToken ct) =>
        {
            using var reader = new StreamReader(ctx.Request.Body, Encoding.UTF8);
            var raw = await reader.ReadToEndAsync(ct);
            var b = JsonNode.Parse(raw) as JsonObject ?? throw new UserError("INVALID_REQUEST", "Send {\"policyKey\", \"version\", \"steps\", \"env\"}.");
            var key = b["policyKey"]?.GetValue<string>() ?? throw new UserError("INVALID_REQUEST", "policyKey is required.");
            var version = (int?)RolloutEngine.AsDouble(b["version"]) ?? throw new UserError("INVALID_REQUEST", "version is required.");
            var env = b["env"]?.GetValue<string>() ?? throw new UserError("INVALID_REQUEST", "env is required.");
            var steps = (b["steps"] as JsonArray)?.Select(n => n!.ToString()).ToList();

            ctx.RequireApproverInProd(env);

            return await Write.Once(ctx, db, raw, async conn =>
            {
                // The start runs in the same transaction as the idempotency record, so they commit together.
                var r = await engine.StartAsync(conn, Db.DefaultTenant, key, version, steps, env, ctx.Caller().Name, ct);
                return (201, JsonSerializer.Serialize(await Dto(engine, r, ct), Web));
            }, ct);
        });

        // POST /v1/rollouts/{id}:pause  :resume  :rollback  :promote
        v1.MapPost("/rollouts/{idAction}", async (string idAction, HttpContext ctx, RolloutEngine engine, CancellationToken ct) =>
        {
            var colon = idAction.LastIndexOf(':');
            if (colon < 0) throw new UserError("NOT_FOUND", "Use /v1/rollouts/{id}:pause, :resume, :rollback or :promote.", 404);
            var id = ParseId(idAction[..colon]);
            var actor = ctx.Caller().Name;
            // Stopping a change is safe for any editor. Moving it on in production needs an approver.
            if (idAction[(colon + 1)..] is "promote" or "resume")
                ctx.RequireApproverInProd((await engine.GetAsync(Db.DefaultTenant, id, ct) ?? throw new UserError("NOT_FOUND", "There is no such rollout.", 404)).Environment);
            var r = idAction[(colon + 1)..] switch
            {
                "pause" => await engine.PauseAsync(Db.DefaultTenant, id, actor, ct),
                "resume" => await engine.ResumeAsync(Db.DefaultTenant, id, actor, ct),
                "rollback" => await engine.RollbackAsync(Db.DefaultTenant, id, actor, ct),
                "promote" => await engine.PromoteAsync(Db.DefaultTenant, id, actor, ct),
                _ => throw new UserError("NOT_FOUND", "Use :pause, :resume, :rollback or :promote.", 404),
            };
            return Results.Ok(await Dto(engine, r, ct));
        });

        // Server-Sent Events: snapshot first, then delta whenever the rollout changes, and a ping every few seconds.
        v1.MapGet("/rollouts/{id}/watch", async (string id, HttpContext ctx, RolloutEngine engine, CancellationToken ct) =>
        {
            var rid = ParseId(id);
            var first = await engine.GetAsync(Db.DefaultTenant, rid, ct);
            if (first is null) { ctx.Response.StatusCode = 404; return; }
            // Each open stream polls the database, so the number of them is limited.
            if (Interlocked.Increment(ref _openStreams) > MaxStreams)
            {
                Interlocked.Decrement(ref _openStreams);
                ctx.Response.StatusCode = 503;
                ctx.Response.Headers.RetryAfter = "5";
                return;
            }
            ctx.Response.Headers.ContentType = "text/event-stream";
            ctx.Response.Headers.CacheControl = "no-cache";
            ctx.Response.Headers["X-Accel-Buffering"] = "no";

            async Task Send(string name, int? eventId, object data)
            {
                var sb = new StringBuilder();
                if (eventId is { } n) sb.Append("id: ").Append(n).Append('\n');
                sb.Append("event: ").Append(name).Append("\ndata: ").Append(JsonSerializer.Serialize(data, Web)).Append("\n\n");
                await ctx.Response.WriteAsync(sb.ToString(), ct);
                await ctx.Response.Body.FlushAsync(ct);
            }

            try
            {
                var seen = first.Generation;
                var results = 0;
                var seenFinished = !first.IsActive;
                await Send("snapshot", seen, new { rollout = await Dto(engine, first, ct) });
                var lastPing = DateTimeOffset.UtcNow;
                while (!ct.IsCancellationRequested)
                {
                    // A finished rollout cannot change, so it is checked rarely instead of every second.
                    await Task.Delay(seenFinished ? 15000 : 1000, ct);
                    var now = await engine.GetAsync(Db.DefaultTenant, rid, ct);
                    if (now is null) break;
                    var gates = await engine.GateResultsAsync(Db.DefaultTenant, rid, ct);
                    var changed = now.Generation != seen || gates.Count != results || gates.Any(g => g.EvaluatedAt > lastPing.AddSeconds(-1));
                    if (changed)
                    {
                        seen = now.Generation;
                        results = gates.Count;
                        seenFinished = !now.IsActive;
                        await Send("delta", seen, new { rollout = RolloutDto(now, gates) });
                        lastPing = DateTimeOffset.UtcNow;
                    }
                    else if (DateTimeOffset.UtcNow - lastPing > TimeSpan.FromSeconds(2.5))
                    {
                        await Send("ping", null, new { ts = DateTimeOffset.UtcNow });
                        lastPing = DateTimeOffset.UtcNow;
                    }
                }
            }
            catch (OperationCanceledException) { /* the client left */ }
            finally { Interlocked.Decrement(ref _openStreams); }
        });

        // ---------------------------------------------------------------- the rest of the console
        v1.MapGet("/overview", async (HttpContext ctx, ConsoleStore store, CancellationToken ct) =>
        {
            var o = await store.OverviewAsync(Db.DefaultTenant, Env(ctx), ct);
            return Results.Ok(new
            {
                decisions24h = o.Decisions24h, blocked24h = o.Blocked24h, heldForApproval = o.HeldForApproval,
                agentsConnected = o.AgentsConnected, agentsTotal = o.AgentsTotal,
                decisionsSeries = o.DecisionsSeries, blockedSeries = o.BlockedSeries,
                user = new { name = ctx.Caller().Name, role = ctx.Caller().Role.ToString().ToLowerInvariant() }, workspace = "default",
            });
        });

        // Change Insights (ADR 0017).
        v1.MapGet("/incidents", async (HttpContext ctx, InsightsStore insights, CancellationToken ct) =>
            Results.Ok(new { items = await insights.ListAsync(Db.DefaultTenant, Env(ctx), ct) }));
        v1.MapGet("/incidents/{id}", async (string id, InsightsStore insights, CancellationToken ct) =>
        {
            var found = Guid.TryParse(id, out var g) ? await insights.GetAsync(Db.DefaultTenant, g, ct) : null;
            return found is null ? throw new UserError("NOT_FOUND", "There is no incident with that id.", 404) : Results.Ok(found);
        });

        // Tell Tollgate about a change made elsewhere (a deploy, a config edit, a Terraform apply, a model release),
        // so it can be a suspect. Rule rollouts are read from Tollgate itself and need no report.
        v1.MapPost("/changes", async (HttpContext ctx, InsightsStore insights, CancellationToken ct) =>
        {
            using var reader = new StreamReader(ctx.Request.Body, Encoding.UTF8);
            var b = JsonNode.Parse(await reader.ReadToEndAsync(ct)) as JsonObject
                ?? throw new UserError("INVALID_REQUEST", "Send {\"env\", \"kind\", \"label\", \"changedAt\", \"scope\"}.");
            static string Text(JsonNode? n, string name, bool required)
            {
                if (n is null) return required ? throw new UserError("INVALID_REQUEST", $"{name} is required.") : "";
                return n is JsonValue v && v.TryGetValue<string>(out var s) ? s : throw new UserError("INVALID_REQUEST", $"{name} must be text.");
            }
            var env = Text(b["env"], "env", true);
            var kind = Text(b["kind"], "kind", true);
            var label = Text(b["label"], "label", true);
            var at = DateTimeOffset.UtcNow;
            if (b["changedAt"] is { } t && !DateTimeOffset.TryParse(Text(t, "changedAt", true), null, System.Globalization.DateTimeStyles.AssumeUniversal, out at))
                throw new UserError("INVALID_REQUEST", "changedAt must be a date and time such as 2026-12-02T09:40:00Z.");
            var scope = b["scope"] is { } sc ? JsonDocument.Parse(sc.ToJsonString()).RootElement.Clone() : default;
            var id = await insights.AddChangeAsync(Db.DefaultTenant, env, kind, label, at, scope, Text(b["source"], "source", false), ct);
            return Results.Json(new { id }, Web, statusCode: 201);
        });
        v1.MapGet("/changes", async (HttpContext ctx, InsightsStore insights, CancellationToken ct) =>
            Results.Ok(new { items = await insights.ChangesAsync(Db.DefaultTenant, Env(ctx), DateTimeOffset.UtcNow.AddHours(-24), ct) }));

        v1.MapGet("/agents", async (HttpContext ctx, ConsoleStore store, CancellationToken ct) =>
        {
            var env = Env(ctx);
            var agents = await store.AgentsAsync(Db.DefaultTenant, env, ct);
            var bundle = await store.LatestBundleVersionAsync(Db.DefaultTenant, env, ct);
            return Results.Ok(new
            {
                items = agents.Select(a => new
                {
                    id = a.Id, name = a.Id, group = "", gateway = "", connected = a.Connected, lastSeen = a.LastSeen,
                    bundleVersion = bundle, onNewRule = false,
                }),
            });
        });

        v1.MapGet("/keys", async (HttpContext ctx, ConsoleStore store, CancellationToken ct) =>
        {
            var keys = await store.KeysAsync(Db.DefaultTenant, Env(ctx), ct);
            return Results.Ok(new { items = keys.Select(k => new { id = k.Id, name = k.Name, prefix = k.Prefix, createdAt = k.CreatedAt, lastUsed = (DateTimeOffset?)null, env = k.Environment }) });
        });

        v1.MapPost("/keys", async (HttpContext ctx, ConsoleStore store, KeyStore keys, CancellationToken ct) =>
        {
            using var reader = new StreamReader(ctx.Request.Body, Encoding.UTF8);
            var b = JsonNode.Parse(await reader.ReadToEndAsync(ct)) as JsonObject ?? throw new UserError("INVALID_REQUEST", "Send {\"env\", \"name\"}.");
            var env = b["env"]?.GetValue<string>() ?? throw new UserError("INVALID_REQUEST", "env is required.");
            var name = b["name"]?.GetValue<string>() ?? throw new UserError("INVALID_REQUEST", "name is required.");
            var project = b["project"]?.GetValue<string>() ?? await store.OnlyProjectAsync(Db.DefaultTenant, ct)
                ?? throw new UserError("INVALID_REQUEST", "There is more than one project. Add \"project\" to say which.");
            var made = await keys.CreateAsync(Db.DefaultTenant, project, env, name, ctx.Caller().Name, ct);
            ctx.Response.Headers.CacheControl = "no-store";
            return Results.Json(new
            {
                key = new { id = made.Id, name = made.Name, prefix = made.Prefix, createdAt = made.CreatedAt, lastUsed = (DateTimeOffset?)null, env },
                secret = made.Secret,
            }, Web, statusCode: 201);
        });

        // People and their roles live in the sign-in service (ADR 0020), so only the built-in admin is listed here.
        v1.MapGet("/members", () => Results.Ok(new { items = new[] { new { id = "admin", name = "Admin", email = "", role = "admin" } } }));

        v1.MapGet("/audit", async (ConsoleStore store, CancellationToken ct) =>
        {
            var rows = await store.AuditAsync(Db.DefaultTenant, 200, ct);
            return Results.Ok(new { items = rows.Select(a => new { id = a.Id.ToString(), ts = a.Time, actor = a.Actor, action = a.Action, target = a.Target }) });
        });
    }
}

/// <summary>Runs a write once, with an Idempotency-Key. See WriteOnce in Program.cs.</summary>
public static class Write
{
    public static async Task<IResult> Once(HttpContext ctx, Db db, string rawBody, Func<Npgsql.NpgsqlConnection, Task<(int, string)>> write, CancellationToken ct)
    {
        var idem = ctx.Request.Headers["Idempotency-Key"].ToString();
        (int Status, string Body) result;
        if (idem.Length == 0)
            result = await db.InTenantAsync(Db.DefaultTenant, write, ct);
        else
        {
            var hash = Convert.ToHexString(System.Security.Cryptography.SHA256.HashData(Encoding.UTF8.GetBytes($"{ctx.Request.Method}\n{ctx.Request.Path}\n{rawBody}")));
            result = await Idempotency.RunAsync(db, Db.DefaultTenant, idem, hash, write, ct);
        }
        return Results.Text(result.Body, "application/json", statusCode: result.Status);
    }
}
