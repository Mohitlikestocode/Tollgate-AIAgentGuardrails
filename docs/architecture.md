# How Tollgate works

Think of a toll gate on a road. Every time an AI agent wants to use a tool (send an email, give a refund), it has to pass
a checkpoint that looks at the rules. The rest of the system exists to change those rules without breaking the agents.

## 1. The whole system

![Architecture](diagrams/1-architecture.png)

**Blue, a rule change goes out**

1. You edit a rule in the web console or with `tg`.
2. `policy-api` asks the `compiler` to check it, and later to sign the bundle of rules.
3. It is saved in PostgreSQL.
4. The `relay` notices the new bundle.
5. The relay pushes it to every `gateway`, which checks the signature before using it.

**Green, one tool call**

- A. The agent asks the gateway, not the tool.
- B. If the rules allow it, the gateway calls the tool.
- C. The tool's answer is checked too.
- D. The agent gets the answer, with personal data removed.

**Orange, results come back**

6. and 7. The gateway reports what it decided, without the call's contents, and the relay stores it.
8. and 9. The rollout controller reads those decisions and asks the `canary-judge` whether the new rule is worse. It then
moves the rollout on, waits, or undoes it.

The gateway keeps a copy of the rules on disk, so checks carry on if the control plane is down.

## 2. One tool call

![One tool call](diagrams/2-one-tool-call.png)

## 3. Changing a rule safely

![Safe rollout](diagrams/3-safe-rollout.png)

## The pieces

| Piece | Language | One line |
|---|---|---|
| policy-api | C# (.NET 10) | The brain: rules, rollouts, audit log, sign-in |
| compiler | Go | Checks rules and signs them |
| relay | Go | Delivers rules, collects decisions |
| gateway | Go | The checkpoint itself |
| canary-judge | Go | Statistics: is the new rule worse? |
| classifier | Python | Spots injected instructions (trained on made-up data) |
| ranker | Python | Ranks which change caused a spike (tried on simulated incidents) |
| console | React, TypeScript | The web screens |

Not drawn because they are empty placeholders: `services/rollout-controller` (the controller lives inside policy-api) and
`services/insights-ingest`.

Logos come from [Devicon](https://devicon.dev) (MIT) and [Simple Icons](https://simpleicons.org) (CC0). The marks belong
to their owners.
