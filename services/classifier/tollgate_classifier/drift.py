"""Drift monitor and retrain trigger.

The monitor compares the scores the live model gives now with the scores it gave on a fixed reference set at training
time, using the population stability index (PSI). PSI under 0.1 is calm, 0.1 to 0.25 is worth watching, over 0.25 means
the traffic has changed enough to retrain. These cut-offs are the common rule of thumb, not something proven for this model.

Drift in scores says the INPUTS changed. It does not say the model got worse. A retrain is only a candidate: it still has
to pass the evaluation gates and then go through a Tollgate rollout like any other rule change.
"""

from __future__ import annotations

import math
from collections.abc import Sequence

import numpy as np

WATCH = 0.1
RETRAIN = 0.25
MIN_SAMPLES = 200  # below this a PSI is noise


def psi(reference: Sequence[float], current: Sequence[float], bins: int = 10) -> float:
    ref = np.asarray(reference, dtype=float)
    cur = np.asarray(current, dtype=float)
    if len(ref) == 0 or len(cur) == 0:
        raise ValueError("both score lists must have values")
    # Bins from reference quantiles, so each reference bin holds about the same count. Ties collapse bins.
    edges = np.unique(np.quantile(ref, np.linspace(0, 1, bins + 1)))
    if len(edges) < 3:
        edges = np.array([0.0, 0.5, 1.0])
    edges[0], edges[-1] = -math.inf, math.inf
    r = np.histogram(ref, edges)[0] / len(ref)
    c = np.histogram(cur, edges)[0] / len(cur)
    eps = 1e-4
    r, c = np.clip(r, eps, None), np.clip(c, eps, None)
    return float(np.sum((c - r) * np.log(c / r)))


def drift_report(reference: Sequence[float], current: Sequence[float]) -> dict:
    n = len(current)
    if n < MIN_SAMPLES:
        return {"samples": n, "psi": None, "status": "not_enough_data", "retrain": False}
    v = psi(reference, current)
    status = "stable" if v < WATCH else "watch" if v < RETRAIN else "drifted"
    return {"samples": n, "psi": round(v, 4), "status": status, "retrain": status == "drifted"}
