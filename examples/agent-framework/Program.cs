// A support agent built with Microsoft Agent Framework whose tool calls go through Tollgate. Tools are reached over
// MCP, so the only change from an unguarded agent is the address (the gateway) and four signed headers.
//
//   dotnet run --project examples/agent-framework              a local model in Ollama decides what to call
//   dotnet run --project examples/agent-framework -- --no-model   the same calls, scripted
//
// Needs `make up` and `make demo`. Settings: GATEWAY_URL, TG_AGENT_SECRET (read from .env), OLLAMA_URL, OLLAMA_MODEL.
using Microsoft.Agents.AI;
using Microsoft.Extensions.AI;
using ModelContextProtocol;
using ModelContextProtocol.Client;
using OllamaSharp;
using Tollgate.Examples.AgentFramework;

static string Env(string name, string fallback) => Environment.GetEnvironmentVariable(name) is { Length: > 0 } v ? v : fallback;

var secret = Env("TG_AGENT_SECRET", File.Exists(".env")
    ? File.ReadLines(".env").FirstOrDefault(l => l.StartsWith("TG_AGENT_SECRET="))?.Split('=', 2)[1].Trim() ?? ""
    : "");
if (secret.Length == 0)
{
    Console.Error.WriteLine("Set TG_AGENT_SECRET (it is in .env), or run this from the repo root.");
    return 1;
}
var gateway = new Uri(Env("GATEWAY_URL", "http://127.0.0.1:8083").TrimEnd('/') + "/mcp/toolbox");

using var http = new HttpClient(new TollgateIdentity(secret, "support-bot", ["support-agents"]));
await using var transport = new HttpClientTransport(new HttpClientTransportOptions { Endpoint = gateway, TransportMode = HttpTransportMode.StreamableHttp }, http, ownsHttpClient: false);
await using var mcp = await McpClient.CreateAsync(transport);
var tools = await mcp.ListToolsAsync();
Console.WriteLine($"Connected through Tollgate. Tools: {string.Join(", ", tools.Select(t => t.Name))}");

// Calls one tool and prints what the agent got back. A block arrives as an MCP error that says why.
async Task<string> Call(McpClientTool tool, IDictionary<string, object?> args, CancellationToken ct)
{
    string answer;
    try
    {
        var result = await tool.CallAsync(new Dictionary<string, object?>(args), cancellationToken: ct);
        answer = string.Join("\n", result.Content.OfType<ModelContextProtocol.Protocol.TextContentBlock>().Select(c => c.Text));
    }
    catch (McpException e) { answer = e.Message; }
    Console.WriteLine($"  {tool.Name} {System.Text.Json.JsonSerializer.Serialize(args)}\n    -> {answer}");
    return answer;
}

if (args.Contains("--no-model"))
{
    McpClientTool Tool(string name) => tools.First(t => t.Name == name);
    await Call(Tool("crm.refund"), new Dictionary<string, object?> { ["order_id"] = "A-100", ["amount"] = 100 }, default);
    await Call(Tool("crm.refund"), new Dictionary<string, object?> { ["order_id"] = "A-101", ["amount"] = 9000 }, default);
    await Call(Tool("db.query"), new Dictionary<string, object?> { ["customer_id"] = "C-7" }, default);
    return 0;
}

// The model sees each MCP tool as an ordinary function. A block is returned to it as text, so it can tell the customer.
var functions = tools.Select(t => (AITool)new GuardedTool(t, Call)).ToList();
var model = new OllamaApiClient(new Uri(Env("OLLAMA_URL", "http://127.0.0.1:11434")), Env("OLLAMA_MODEL", "qwen2.5:1.5b-instruct"));
AIAgent agent = model.AsAIAgent(
    instructions: "You are a customer support agent. Use the tools to do what is asked. If a tool call is blocked, say so and why. Keep answers short.",
    tools: functions);

foreach (var request in new[] { "Refund 100 on order A-100.", "Refund 9000 on order A-101." })
{
    Console.WriteLine($"\nCustomer: {request}");
    var reply = await agent.RunAsync(request);
    Console.WriteLine($"Agent: {reply.Text}");
}
return 0;

/// <summary>An MCP tool with the name, description and arguments the server declared, whose calls go through Call.</summary>
sealed class GuardedTool(McpClientTool inner, Func<McpClientTool, IDictionary<string, object?>, CancellationToken, Task<string>> call) : DelegatingAIFunction(inner)
{
    protected override async ValueTask<object?> InvokeCoreAsync(AIFunctionArguments arguments, CancellationToken cancellationToken) =>
        await call(inner, arguments, cancellationToken);
}
