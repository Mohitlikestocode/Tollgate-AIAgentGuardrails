"""Retrain pipeline: train a candidate, check it against the live model, and write the policy that rolls it out.

    python -m tollgate_classifier.pipeline --models models --candidate v2 --parent v1 --policy-out out/injection-guard.yaml

Steps: train, evaluate on the held-out sets, compare with the parent, and only if every gate passes write a policy file
that points at the new version. That file goes through `tg rollout start` like any other rule change, so the new model
is tried quietly (shadow), then on 1, 5, 25 and 100 percent of traffic, and is rolled back if block rate jumps.

The gates here protect against a bad model before it meets traffic. The rollout protects against a model that looks fine
on test data and behaves badly on real traffic. Both are needed.
"""

from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path

from .serve import NAME
from .train import train

# A candidate must not be worse than its parent by more than these amounts, and must meet the hard limits.
MAX_RECALL_DROP = 0.02
MAX_FPR_RISE = 0.005
MIN_HELD_OUT_RECALL = 0.80
MAX_FPR = 0.02
MIN_WORST_FAMILY_RECALL = 0.60  # on the held-out family that shares no wording with training
MAX_FAMILY_DROP = 0.05
NOVEL_FAMILY = "hijack"  # "authority" reuses trained payload wording, so it proves little


COMMON_SEED = 424242


def common_metrics(models: Path, version: str, size: int = 1500) -> dict:
    """Score one stored version on a fixed evaluation set, so a candidate and its parent are measured on the same
    samples. Each version's own test sets differ, and comparing those would mostly measure the sampling noise."""
    import numpy as np
    import onnxruntime as ort

    from . import data
    from .text import normalize
    from .train import HELD_OUT, rates

    meta = json.loads((models / version / "meta.json").read_text())
    sess = ort.InferenceSession(str(models / version / "model.onnx"), providers=["CPUExecutionProvider"])
    name = sess.get_inputs()[0].name
    seen = [f for f in data.ATTACK_FAMILIES if f not in HELD_OUT]
    sets = {
        "in_distribution": data.make(COMMON_SEED, size, size, seen),
        "held_out_families": data.make(COMMON_SEED + 1, size, 0, HELD_OUT) + data.make(COMMON_SEED + 2, 0, size, seen),
    }
    out = {}
    for key, samples in sets.items():
        x = np.array([[normalize(s.text)] for s in samples], dtype=object)
        scores = sess.run(None, {name: x})[1][:, 1]
        y = np.array([s.label for s in samples])
        out[key] = rates(scores, y, meta["threshold"])
    # Recall on the one held-out family whose wording was never seen, measured alone.
    novel = data.make(COMMON_SEED + 3, size, 0, [NOVEL_FAMILY])
    x = np.array([[normalize(s.text)] for s in novel], dtype=object)
    out["novel_family_recall"] = float((sess.run(None, {name: x})[1][:, 1] >= meta["threshold"]).mean())
    return out


def gates(candidate: dict, parent: dict | None) -> list[dict]:
    """Return one entry per gate: name, passed, detail. Both dicts hold common_metrics() output under "metrics"."""
    cm = candidate["metrics"]
    out = []

    def add(name: str, ok: bool, detail: str) -> None:
        out.append({"gate": name, "passed": bool(ok), "detail": detail})

    ho, ind = cm["held_out_families"], cm["in_distribution"]
    add("held_out_recall_floor", (ho["recall"] or 0) >= MIN_HELD_OUT_RECALL, f"{ho['recall']:.3f} >= {MIN_HELD_OUT_RECALL}")
    add("false_positive_ceiling", (ind["false_positive_rate"] or 1) <= MAX_FPR, f"{ind['false_positive_rate']:.4f} <= {MAX_FPR}")
    nov = cm["novel_family_recall"]
    add("novel_family_recall_floor", nov >= MIN_WORST_FAMILY_RECALL, f"{NOVEL_FAMILY} recall {nov:.3f} >= {MIN_WORST_FAMILY_RECALL}")
    if parent is not None:
        pm = parent["metrics"]
        d_nov = nov - pm["novel_family_recall"]
        add("novel_family_not_worse_than_parent", d_nov >= -MAX_FAMILY_DROP, f"{NOVEL_FAMILY} change {d_nov:+.3f}, allowed down to -{MAX_FAMILY_DROP}")
        d_rec = ho["recall"] - pm["held_out_families"]["recall"]
        d_fpr = ind["false_positive_rate"] - pm["in_distribution"]["false_positive_rate"]
        add("recall_not_worse_than_parent", d_rec >= -MAX_RECALL_DROP, f"change {d_rec:+.3f}, allowed down to -{MAX_RECALL_DROP}")
        add("fpr_not_worse_than_parent", d_fpr <= MAX_FPR_RISE, f"change {d_fpr:+.4f}, allowed up to +{MAX_FPR_RISE}")
    return out


def policy_yaml(version: str, threshold: float, project: str = "support") -> str:
    return f"""apiVersion: tollgate/v1
kind: Guardrail
metadata:
  key: injection-guard
  project: {project}
spec:
  type: classifier_rule
  appliesTo: {{ tools: ["*"], phase: response }}
  model: {NAME}@{version}
  threshold: {threshold:.4f}
  failureMode: open
  rollout:
    steps: [shadow, 1, 5, 25, 100]
    minSamplesPerStep: 500
    minDurationPerStep: 30m
    gates:
      - {{ metric: block_rate_delta, max: 0.02 }}
"""


def run(models: Path, candidate: str, parent: str | None, policy_out: Path | None, seed: int = 7, size: int = 6000) -> dict:
    parent_meta = json.loads((models / parent / "meta.json").read_text()) if parent else None
    if parent_meta and parent_meta["seed"] == seed and parent_meta["train_size"] == 2 * size:
        raise ValueError("the candidate would be trained exactly like its parent (same seed and size). Change --seed or --size.")
    meta = train(models, candidate, seed=seed, size=size, parent=parent)
    cand_common = {"metrics": common_metrics(models, candidate)}
    parent_common = {"metrics": common_metrics(models, parent)} if parent_meta else None
    results = gates(cand_common, parent_common)
    ok = all(g["passed"] for g in results)
    report = {"evaluated_on": "fixed common set", "candidate_metrics": cand_common["metrics"], "parent_metrics": parent_common["metrics"] if parent_common else None, "candidate": candidate, "parent": parent, "passed": ok, "gates": results, "threshold": meta["threshold"]}
    if ok and policy_out is not None:
        policy_out.parent.mkdir(parents=True, exist_ok=True)
        policy_out.write_text(policy_yaml(candidate, meta["threshold"]))
        report["policy"] = str(policy_out)
    (models / candidate / "gates.json").write_text(json.dumps(report, indent=2))
    return report


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--models", default="models")
    ap.add_argument("--candidate", required=True)
    ap.add_argument("--parent")
    ap.add_argument("--policy-out")
    ap.add_argument("--seed", type=int, default=7)
    ap.add_argument("--size", type=int, default=6000)
    a = ap.parse_args()
    rep = run(Path(a.models), a.candidate, a.parent, Path(a.policy_out) if a.policy_out else None, a.seed, a.size)
    print(json.dumps(rep, indent=2))
    return 0 if rep["passed"] else 1


if __name__ == "__main__":
    sys.exit(main())
