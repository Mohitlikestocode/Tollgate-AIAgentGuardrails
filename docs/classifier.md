# Prompt injection classifier

A small model that reads the text a tool returns (or the arguments an agent sends) and gives a score from 0 to 1 for
"this text is trying to give the agent instructions". A `classifier_rule` blocks the call when the score reaches its
threshold. The design is in [ADR 0016](adr/0016-classifier-pipeline.md).

## Read this first

- The training data is **synthetic**: templates written by the developers, with random names, amounts and wording. It is
  not real traffic and not a public benchmark.
- So the scores below say how well the model learns these families of attack. They say **nothing reliable about real
  attackers**, who write their own text.
- The model is a bag of words (TF-IDF with word pairs, then logistic regression). It cannot read meaning. A paraphrase
  that uses none of the trained words can pass. Use it as one layer next to tool permissions and content rules, never alone.

## What was measured

From `bench/results/classifier-v1-v2-20261202.json`. v1 was trained on 5 of 7 attack families. The other two (`hijack`,
`authority`) were never shown to it and make up the "held out" test.

| Test | Attacks caught | Normal text blocked |
|---|---|---|
| v1, seen families, new samples | 100% | 1.3% |
| v1, two families it never saw, together | 87.3% | 1.3% |
| v1, `authority` alone | 100% | |
| v1, `hijack` alone | 73.7% | |

Only `hijack` (text that tells the agent to call a tool) is a fair test of a new attack, because it shares no wording with
the families v1 trained on. `authority` reuses the same payload wording as trained families, so its 100% proves nothing,
and the 87.3% blend is flattered by it. Quote the 73.7%, not the blend. The seen-family 100% is too easy to quote at all.
v2 (a retrain with a different seed) scored 68.8% on `hijack`.

The threshold was chosen so that about 1% of normal validation text is blocked, and the measured rate was 1.3%. The threshold
value is very low (about 0.022), so real text that happens to share a few trained words may score above it. The real false
positive rate on real traffic is unknown. Run a rule in shadow first, which is what the release flow does.

## Parts

| Part | Where |
|---|---|
| Data generator (seeded, reproducible) | `services/classifier/tollgate_classifier/data.py` |
| Text clean-up, used by training and serving | `.../text.py` (folds look-alike letters, zero-width marks, `1gn0re`, `i g n o r e`) |
| Training and ONNX export | `.../train.py`, `make train-classifier` |
| Serving (onnxruntime behind a plain HTTP server) | `.../serve.py` |
| Drift check (PSI) | `.../drift.py`, `GET /v1/drift` |
| Retrain pipeline with gates | `.../pipeline.py` |
| Go client | `services/evaluator/httpclassifier.go` |

## Run it

```
cd services/classifier
python -m tollgate_classifier.train --out models --version v1
python -m tollgate_classifier.serve --models models --listen 127.0.0.1:8090
```

Point the gateway at it with `TG_CLASSIFIER_URL=http://127.0.0.1:8090`, or in Go code
`tollgate.Options{Classifier: evaluator.NewHTTPClassifier(url, token)}`. Set `TG_CLASSIFIER_TOKEN` on the service to require a
bearer token. The Go client waits 250 ms for each request. Text longer than 20,000 characters is scored in overlapping
windows and the highest score wins, so padding in front of an attack does not hide it. Text that would need more than 10
windows is refused as too long to check, and the rule's failure mode decides.

An example policy is `examples/policies/injection-guard.yaml`.

## Releasing a new model version

A model version is part of the rule (`model: tollgate-injection@v2`), so Tollgate rolls it out like any rule change.

```
python -m tollgate_classifier.pipeline --models models --candidate v2 --parent v1 --seed 11 --policy-out out/injection-guard.yaml
tg rollout start ...   # the policy file above: shadow, then 1, 5, 25, 100 percent
```

The pipeline trains the candidate and measures it and its parent on the same fixed test set. It refuses a candidate trained
exactly like its parent (same seed and size). It writes the policy only if all gates pass: held-out recall at least 0.80,
`hijack` recall at least 0.60 and no more than 5 points below the parent, normal text blocked at most 2%, blended recall no
more than 2 points below the parent, blocked rate no more than 0.5 points above the parent. The recorded v2 is a reseed of
v1, made to exercise the gates, not a model trained on new data. The rollout then protects against what test data cannot show: if the
new version blocks too much real traffic, the judge rolls it back.

The service keeps every version it finds, so v1 stays available while v2 is on part of the traffic. An unknown version is a
404, never a quiet fallback to another one.

## Drift

`GET /v1/drift` compares the scores the model gives now with its scores on a fixed reference set from training, using the
population stability index. Under 0.1 is calm, 0.1 to 0.25 is worth watching, over 0.25 sets `retrain: true`. It needs 200
scored texts before it says anything. The scores include attempted attacks, so a burst of injections also moves it. Drift says the inputs changed, not that the model got worse. Retraining is then a
candidate that has to pass the gates and a rollout.

## Not done

- No real attack data and no public benchmark run. This is the main limit.
- No transformer model. It needs data and hardware this project does not have.
- No scheduled drift job. The check exists and the retrain pipeline exists, but nothing calls one from the other yet
  (`TODO(phase-4b)`).
- The classifier is in Docker Compose (`make up` builds it, training the model during the image build) and its container was
  run and scored an attack. It is not in the Helm chart yet (`TODO(phase-4b)`).
