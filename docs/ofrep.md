# Flags over HTTP (OFREP)

The relay answers the OpenFeature Remote Evaluation Protocol, for clients that do not have a Tollgate SDK.

```
POST /ofrep/v1/evaluate/flags/{key}    one flag
POST /ofrep/v1/evaluate/flags          every flag of the environment
Authorization: Bearer <SDK key>
{"context": {"targetingKey": "agent-1", "team": "support"}}
```

The SDK key picks the environment. `targetingKey` is the agent or user the answer is for. Other context entries are attributes. Text, numbers and true or false are compared as text, objects and lists are ignored.

A good answer is `{"key","value","variant","reason","metadata":{"version"}}`. Errors are `{"key","errorCode","errorDetails"}`: 404 `FLAG_NOT_FOUND`, 400 `PARSE_ERROR`.

## What to know

- The answers come from the same code and test cases as the SDKs (`conformance/flags.json`).
- The relay does not check the bundle signature for these answers, because it is part of the trusted side. A client that must not trust the relay should use an SDK, which verifies the signature itself.
- Not done: ETag on the bulk call, and a run with a third party OFREP provider. It has been tested only with the tests in this repository.
