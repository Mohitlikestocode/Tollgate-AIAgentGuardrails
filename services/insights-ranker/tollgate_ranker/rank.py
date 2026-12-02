"""Train and score the suspect ranker (LightGBM LambdaRank), and measure it against simple baselines.

The ranker decides the order. The words shown to a person come from reason(), which only reads the same numbers, so the
explanation can never claim something the ranker did not see.
"""

from __future__ import annotations

import argparse
import json
import time
from pathlib import Path

import lightgbm as lgb
import numpy as np

from . import sim
from .features import NAMES, featurize

TRAIN_SEED, VAL_SEED, TEST_SEED = 1_000, 100_000, 5_000_000
PARAMS = {
    "objective": "lambdarank", "metric": "ndcg", "eval_at": [1, 3], "learning_rate": 0.05, "num_leaves": 15,
    "min_data_in_leaf": 20, "feature_fraction": 0.9, "bagging_fraction": 0.9, "bagging_freq": 1, "lambda_l2": 1.0,
    "verbose": -1, "seed": 11, "num_threads": 2,
}


def _group(incidents: list[dict]):
    x = np.vstack([featurize(i["candidates"]) for i in incidents])
    y = np.concatenate([[1 if k == i["culprit"] else 0 for k in range(len(i["candidates"]))] for i in incidents])
    return x, y, [len(i["candidates"]) for i in incidents]


def train(n_train: int = 1500, n_val: int = 300, rounds: int = 400) -> lgb.Booster:
    xt, yt, gt = _group(sim.dataset(TRAIN_SEED, n_train))
    xv, yv, gv = _group(sim.dataset(VAL_SEED, n_val))
    dt, dv = lgb.Dataset(xt, yt, group=gt, feature_name=NAMES), lgb.Dataset(xv, yv, group=gv, reference=None, feature_name=NAMES)
    return lgb.train(PARAMS, dt, rounds, valid_sets=[dv], callbacks=[lgb.early_stopping(40, verbose=False)])


# Baselines. Each gives a score per candidate, higher means more suspect.
def baseline_recent(incident: dict) -> np.ndarray:
    return -np.array([c["changed_minutes_before"] for c in incident["candidates"]])


def baseline_biggest_shift(incident: dict) -> np.ndarray:
    """Blame the change whose own calls moved the most, with no model and no use of the other calls."""
    x = featurize(incident["candidates"])
    return x[:, NAMES.index("slice_delta")]


def ranks(scores: np.ndarray, culprit: int) -> int:
    """Rank of the culprit, 1 is best. Ties count against the method, so a constant score cannot look good."""
    return int(1 + np.sum(scores > scores[culprit]) + np.sum(scores == scores[culprit]) - 1)


def summarize(rank_list: list[int]) -> dict:
    r = np.array(rank_list)
    return {"top1": float(np.mean(r <= 1)), "top3": float(np.mean(r <= 3)), "mrr": float(np.mean(1.0 / r)), "n": len(r)}


def bootstrap_diff(a: list[int], b: list[int], k: int = 3, draws: int = 2000, seed: int = 0) -> list[float]:
    """95% interval for (share of incidents with the culprit in the top k) for a minus b, same incidents."""
    rng = np.random.default_rng(seed)
    ia, ib = np.array(a) <= k, np.array(b) <= k
    n = len(ia)
    d = [ia[idx].mean() - ib[idx].mean() for idx in (rng.integers(0, n, n) for _ in range(draws))]
    return [float(np.percentile(d, 2.5)), float(np.percentile(d, 97.5))]


def evaluate(model: lgb.Booster, n_test: int = 300, decoy_rate: float = 0.55) -> dict:
    test = sim.dataset(TEST_SEED, n_test, decoy_rate)
    ranker, recent, biggest = [], [], []
    t0 = time.perf_counter()
    for inc in test:
        ranker.append(ranks(model.predict(featurize(inc["candidates"])), inc["culprit"]))
    per_incident_ms = (time.perf_counter() - t0) * 1000 / len(test)
    for inc in test:
        recent.append(ranks(baseline_recent(inc), inc["culprit"]))
        biggest.append(ranks(baseline_biggest_shift(inc), inc["culprit"]))
    by_metric = {}
    for m in ("block_rate", "slow_calls"):
        idx = [i for i, inc in enumerate(test) if inc["metric"] == m]
        by_metric[m] = {"ranker": summarize([ranker[i] for i in idx]), "most_recent_change": summarize([recent[i] for i in idx])}
    return {
        "lab": True,
        "incidents": len(test),
        "mean_candidates": float(np.mean([len(i["candidates"]) for i in test])),
        "ranker": summarize(ranker),
        "most_recent_change": summarize(recent),
        "biggest_shift_in_own_calls": summarize(biggest),
        "top3_gain_over_most_recent_95ci": bootstrap_diff(ranker, recent),
        "top1_gain_over_most_recent_95ci": bootstrap_diff(ranker, recent, k=1),
        "by_metric": by_metric,
        "scoring_ms_per_incident": round(per_incident_ms, 3),
        "features": NAMES,
        "importance_gain": {n: float(v) for n, v in zip(NAMES, model.feature_importance("gain"), strict=True)},
    }


def reason(c: dict, f: dict) -> str:
    """One plain sentence from the same numbers the ranker used."""
    when = f"{c['changed_minutes_before']:.0f} minutes before"
    what = "blocked" if f.get("_metric") != "slow_calls" else "slow"
    before, after = f["slice_pre_rate"] * 100, f["slice_post_rate"] * 100
    if f["slice_delta"] > 0.01 and f["diff_in_diff"] > 0.01:
        extra = f" Elsewhere it moved {f['rest_delta'] * 100:+.1f} points." if abs(f["rest_delta"]) >= 0.005 else " Elsewhere it did not move."
        pct = f" It was live for {c['rollout_pct']:.0f}% of traffic." if c.get("rollout_pct", 100) < 100 else ""
        return f"Changed {when} the problem. Calls it can affect went from {before:.1f}% {what} to {after:.1f}%.{extra}{pct}"
    return f"Changed {when} the problem. Calls it can affect did not change much ({before:.1f}% to {after:.1f}% {what})."


def rank_incident(model: lgb.Booster, metric: str, candidates: list[dict]) -> list[dict]:
    from .features import one

    x = featurize(candidates)
    scores = model.predict(x)
    # Spread raw scores into 0..1 for a score bar. The order is what matters.
    lo, hi = float(scores.min()), float(scores.max())
    out = []
    for c, s in zip(candidates, scores, strict=True):
        f = one(c)
        f["_metric"] = metric
        out.append({"id": c["id"], "score": round((float(s) - lo) / (hi - lo) if hi > lo else 0.5, 4), "raw": float(s), "reason": reason(c, f)})
    out.sort(key=lambda r: -r["raw"])
    return out


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out", default="models/ranker")
    ap.add_argument("--report")
    ap.add_argument("--train", type=int, default=1500)
    ap.add_argument("--test", type=int, default=300)
    a = ap.parse_args()
    model = train(a.train)
    Path(a.out).mkdir(parents=True, exist_ok=True)
    model.save_model(str(Path(a.out) / "ranker.txt"))
    rep = evaluate(model, a.test)
    # How much the result depends on the lab's decoys: the same test with no forced late harmless changes.
    calm = evaluate(model, a.test, decoy_rate=0.0)
    rep["without_forced_decoys"] = {k: calm[k] for k in ("ranker", "most_recent_change", "biggest_shift_in_own_calls")}
    rep["train_incidents"] = a.train
    rep["best_iteration"] = model.best_iteration
    text = json.dumps(rep, indent=2)
    if a.report:
        Path(a.report).write_text(text)
    print(json.dumps({k: rep[k] for k in ("incidents", "ranker", "most_recent_change", "biggest_shift_in_own_calls", "top3_gain_over_most_recent_95ci", "without_forced_decoys")}, indent=2))


if __name__ == "__main__":
    main()
