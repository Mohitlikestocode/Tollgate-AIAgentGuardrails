# 0016. Prompt injection classifier pipeline

- Status: accepted
- Date: 2026-12-02

## Context

SPEC Part A asks for a prompt injection classifier whose versions are released through Tollgate itself. The evaluator already
had a `classifier_rule` type and a `Classifier` interface, but no model behind it. The development machine has no GPU and no
access to labelled real attack data.

## Decision

**A small, readable model.** Word 1 and 2 gram TF-IDF into logistic regression, trained with scikit-learn and exported to
ONNX. Only the word analyzer converts to ONNX without custom code, so character n-grams are not used. The text is cleaned
by one function (`normalize`) that both training and serving call, so they cannot drift apart. A transformer would score
better on real attacks but needs data and hardware we do not have. The interface does not change if one is added later.

**Synthetic data, stated as such.** A seeded generator makes benign tool output, hard negatives (normal text that uses words
like "ignore", "send" or "system") and seven attack families, some hidden inside benign text. Two families are held out of
training for a harder test. The model's `meta.json` and the docs both say the data is synthetic and that the scores do not
describe real attackers.

**Serving is plain Python.** onnxruntime behind the standard library HTTP server. Adding a web framework needs approval and
this service has three endpoints. It loads every version in the models folder. A rule names `tollgate-injection@vN` and gets
exactly that version. An unknown version is a 404 so a rollout of v2 can never be served by v1 by accident.

**Go asks over HTTP with a 250 ms limit.** `evaluator.Classifier` now takes the model name, `Score(model, text)`. Errors and
timeouts follow the rule's failure mode, which already existed. The SDK takes an optional `Options.Classifier`, and the
gateway reads `TG_CLASSIFIER_URL`.

**Model versions are rule versions.** The model name is in the rule, so a new model is a policy change and uses the existing
rollout (shadow, 1, 5, 25, 100 with gates and automatic rollback). Before that, a pipeline trains the candidate and measures
it and its parent on one fixed test set. A candidate that is worse than its parent, or misses the hard limits, produces no
policy file.

**Drift is measured as PSI** between live scores and a stored reference. It flags, it does not retrain by itself.

## Consequences

- The numbers measure the templates. Real protection needs real data. This is stated in the docs and in the model files.
- A bag of words model misses paraphrases. The classifier is one layer among several.
- A fixed comparison set means candidates are compared fairly, but if the set stops resembling the traffic the gates stop meaning much.
- Not done: scheduled drift to retrain, Compose and Helm packaging for the classifier, a transformer model (`TODO(phase-4b)`).
