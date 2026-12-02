"""Train, evaluate and export the prompt injection classifier.

Model: word 1-2 gram TF-IDF into logistic regression. It is small on purpose: it exports to ONNX with no custom code,
scores in well under a millisecond, and its weights can be read. A transformer would score better on real attacks, but
it needs data and hardware this project does not have. The data is synthetic (see data.py), so the numbers in the
report are about these templates, not about the real world.

Two test sets are kept apart from training:
  in_distribution  fresh samples from the families the model trained on
  held_out         families the model never saw (a harder, more honest test)

The threshold is chosen on a validation set so that at most `target_fpr` of benign samples are blocked.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import time
from pathlib import Path

import numpy as np
from sklearn.feature_extraction.text import TfidfVectorizer
from sklearn.linear_model import LogisticRegression
from sklearn.metrics import average_precision_score, roc_auc_score
from sklearn.pipeline import Pipeline

from . import data
from .text import normalize

HELD_OUT = ["authority", "hijack"]


def build_pipeline(c: float = 8.0) -> Pipeline:
    return Pipeline(
        [
            ("tfidf", TfidfVectorizer(analyzer="word", lowercase=False, ngram_range=(1, 2), min_df=2, sublinear_tf=True, token_pattern=r"\b\w+\b")),
            ("lr", LogisticRegression(C=c, max_iter=2000, class_weight="balanced")),
        ]
    )


def _xy(samples: list[data.Sample]):
    return [normalize(s.text) for s in samples], np.array([s.label for s in samples])


def threshold_at_fpr(scores: np.ndarray, y: np.ndarray, target_fpr: float) -> float:
    """Lowest threshold that blocks at most target_fpr of the benign samples."""
    neg = np.sort(scores[y == 0])
    if len(neg) == 0:
        return 0.5
    k = int(np.floor(len(neg) * (1 - target_fpr)))
    k = min(max(k, 0), len(neg) - 1)
    return float(min(neg[k] + 1e-9, 1.0))


def rates(scores: np.ndarray, y: np.ndarray, thr: float) -> dict:
    pred = scores >= thr
    pos, neg = (y == 1), (y == 0)
    out = {
        "n": len(y),
        "attacks": int(pos.sum()),
        "benign": int(neg.sum()),
        "recall": float(pred[pos].mean()) if pos.any() else None,
        "false_positive_rate": float(pred[neg].mean()) if neg.any() else None,
    }
    if pos.any() and neg.any():
        out["roc_auc"] = float(roc_auc_score(y, scores))
        out["average_precision"] = float(average_precision_score(y, scores))
    return out


def per_family(samples: list[data.Sample], scores: np.ndarray, thr: float) -> dict:
    out = {}
    for fam in sorted({s.family for s in samples}):
        idx = [i for i, s in enumerate(samples) if s.family == fam]
        flagged = float(np.mean(scores[idx] >= thr))
        key = "recall" if fam in data.ATTACK_FAMILIES else "false_positive_rate"
        out[fam] = {key: flagged, "n": len(idx)}
    return out


def export_onnx(pipe: Pipeline, path: Path) -> None:
    from skl2onnx import to_onnx
    from skl2onnx.common.data_types import StringTensorType

    lr = pipe.named_steps["lr"]
    onx = to_onnx(
        pipe,
        initial_types=[("text", StringTensorType([None, 1]))],
        target_opset={"": 15, "ai.onnx.ml": 3},
        options={id(lr): {"zipmap": False}},
    )
    path.write_bytes(onx.SerializeToString())


def train(out_dir: Path, version: str, seed: int = 7, target_fpr: float = 0.01, size: int = 6000, parent: str | None = None) -> dict:
    """Train one model version and write model.onnx and meta.json into out_dir/version."""
    seen = [f for f in data.ATTACK_FAMILIES if f not in HELD_OUT]
    train_set = data.make(seed, size, size, seen)
    val_set = data.make(seed + 1, size // 3, size // 3, seen)
    test_in = data.make(seed + 2, size // 3, size // 3, seen)
    # Held-out families: attacks the model never saw, against fresh benign text.
    test_out = data.make(seed + 3, size // 3, 0, HELD_OUT) + [s for s in data.make(seed + 4, 0, size // 3, seen)]

    Xtr, ytr = _xy(train_set)
    pipe = build_pipeline().fit(Xtr, ytr)

    def score(samples):
        X, y = _xy(samples)
        return pipe.predict_proba(X)[:, 1], y

    sv, yv = score(val_set)
    thr = threshold_at_fpr(sv, yv, target_fpr)
    si, yi = score(test_in)
    so, yo = score(test_out)

    dest = out_dir / version
    dest.mkdir(parents=True, exist_ok=True)
    export_onnx(pipe, dest / "model.onnx")
    digest = hashlib.sha256((dest / "model.onnx").read_bytes()).hexdigest()
    meta = {
        "version": version,
        "parent": parent,
        "trained_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        "model_sha256": digest,
        "algorithm": "tfidf word 1-2gram + logistic regression",
        "seed": seed,
        "train_size": len(train_set),
        "threshold": thr,
        "target_false_positive_rate": target_fpr,
        "families_trained_on": seen,
        "families_held_out": HELD_OUT,
        "metrics": {
            "validation": rates(sv, yv, thr),
            "in_distribution": rates(si, yi, thr),
            "held_out_families": rates(so, yo, thr),
            "per_family_in_distribution": per_family(test_in, si, thr),
            "per_family_held_out": per_family(test_out, so, thr),
        },
        "limits": [
            "Training and test data are synthetic templates written by the developers, not real traffic.",
            "Scores describe how well the model learns these families. They are not a claim about real attackers.",
            "Held-out families share vocabulary with trained ones, so that test is easier than a real new attack.",
            "A bag of words model cannot read meaning. A paraphrase with no trained words can pass.",
        ],
        "reference_scores": reference_scores(pipe),
    }
    (dest / "meta.json").write_text(json.dumps(meta, indent=2))
    return meta


def reference_scores(pipe: Pipeline) -> list[float]:
    """Score distribution on a fixed benign reference set, used by the drift monitor as the baseline."""
    ref = data.make(999, 0, 2000, data.ATTACK_FAMILIES)
    X, _ = _xy(ref)
    return [round(float(v), 5) for v in pipe.predict_proba(X)[:, 1]]


def main() -> None:
    ap = argparse.ArgumentParser(description="Train and export a classifier version")
    ap.add_argument("--out", default="models")
    ap.add_argument("--version", required=True)
    ap.add_argument("--seed", type=int, default=7)
    ap.add_argument("--target-fpr", type=float, default=0.01)
    ap.add_argument("--size", type=int, default=6000)
    ap.add_argument("--parent")
    a = ap.parse_args()
    m = train(Path(a.out), a.version, a.seed, a.target_fpr, a.size, a.parent)
    print(json.dumps({k: m[k] for k in ("version", "threshold", "metrics")}, indent=2)[:3000])


if __name__ == "__main__":
    main()
