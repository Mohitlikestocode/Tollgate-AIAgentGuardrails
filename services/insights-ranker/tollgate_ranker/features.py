"""Turn the evidence about each candidate change into numbers the ranker can use.

Evidence for one candidate (a dict, same shape from the lab and from the live API):

    id, kind, label            what the change is
    changed_minutes_before     minutes between the change and the start of the anomaly
    rollout_pct                share of traffic the change was live for (100 when it has no rollout)
    slice                      calls the change could affect: pre_total, pre_bad, post_total, post_bad
    rest                       all other calls, same four numbers
    overlap                    how many other candidates touch some of the same calls

"bad" means a blocked call for a block rate incident, or a slow call for a latency incident. "pre" is the window before
the anomaly started and "post" is the window since it started. Training and serving both call featurize(), so the numbers
cannot differ between them.
"""

from __future__ import annotations

import math

import numpy as np

KINDS = ["policy_version", "model_version", "deploy", "config", "terraform"]
NAMES = [
    "minutes_before", "recency_rank", "recency_share", "n_candidates",
    "slice_share", "slice_pre_rate", "slice_post_rate", "slice_delta", "slice_ratio", "slice_z",
    "rest_delta", "diff_in_diff", "excess_share", "rollout_pct", "overlap",
    *[f"kind_{k}" for k in KINDS],
]


def _rate(bad: float, total: float, prior: float = 0.5, strength: float = 2.0) -> float:
    """A rate that stays sane on tiny counts."""
    return (bad + prior * strength * 0.1) / (total + strength) if total >= 0 else 0.0


def _z(p1: float, n1: float, p0: float, n0: float) -> float:
    """Two-proportion z for post (p1, n1) against pre (p0, n0)."""
    if n1 <= 0 or n0 <= 0:
        return 0.0
    p = (p1 * n1 + p0 * n0) / (n1 + n0)
    se = math.sqrt(max(p * (1 - p), 1e-9) * (1 / n1 + 1 / n0))
    return (p1 - p0) / se


def one(c: dict) -> dict:
    s, r = c["slice"], c["rest"]
    sp0, sp1 = _rate(s["pre_bad"], s["pre_total"]), _rate(s["post_bad"], s["post_total"])
    rp0, rp1 = _rate(r["pre_bad"], r["pre_total"]), _rate(r["post_bad"], r["post_total"])
    total_post = s["post_total"] + r["post_total"]
    # Calls that went bad beyond what the pre window predicts, in this slice and overall.
    ex_slice = s["post_bad"] - sp0 * s["post_total"]
    ex_all = ex_slice + (r["post_bad"] - rp0 * r["post_total"])
    excess_share = float(np.clip(ex_slice / ex_all, -1.0, 1.5)) if ex_all > 1e-9 else 0.0
    f = {
        "minutes_before": float(c["changed_minutes_before"]),
        "slice_share": s["post_total"] / total_post if total_post > 0 else 0.0,
        "slice_pre_rate": sp0,
        "slice_post_rate": sp1,
        "slice_delta": sp1 - sp0,
        "slice_ratio": (sp1 + 0.005) / (sp0 + 0.005),
        "slice_z": _z(sp1, s["post_total"], sp0, s["pre_total"]),
        "rest_delta": rp1 - rp0,
        "diff_in_diff": (sp1 - sp0) - (rp1 - rp0),
        "excess_share": excess_share,
        "rollout_pct": float(c.get("rollout_pct", 100.0)),
        "overlap": float(c.get("overlap", 0)),
    }
    for k in KINDS:
        f[f"kind_{k}"] = 1.0 if c["kind"] == k else 0.0
    return f


def featurize(candidates: list[dict]) -> np.ndarray:
    """One row per candidate, in NAMES order. Includes features that compare candidates with each other."""
    rows = [one(c) for c in candidates]
    n = len(rows)
    order = sorted(range(n), key=lambda i: rows[i]["minutes_before"])  # most recent first
    rank = [0] * n
    for pos, i in enumerate(order):
        rank[i] = pos + 1
    for i, row in enumerate(rows):
        row["recency_rank"] = float(rank[i])
        row["recency_share"] = rank[i] / n
        row["n_candidates"] = float(n)
    return np.array([[row[k] for k in NAMES] for row in rows], dtype=float)
