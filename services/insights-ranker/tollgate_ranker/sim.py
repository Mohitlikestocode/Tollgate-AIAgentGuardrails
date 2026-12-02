"""Fault-injection lab: make incidents whose true cause is known.

Real companies rarely know why an incident happened, so they cannot train a ranker. Here a simulator ships a known-bad
change on purpose, hides it among harmless changes, and records which one it was. Every incident made here is labelled
"lab" and the report says so: scores measured on it describe this simulator, not production.

The world has a handful of "cells" (a cell is a group of calls, for example one agent group using one tool). Every change
touches some cells. The culprit raises the share of bad calls (blocked, or slow) in its cells. Harmless changes touch
cells and do nothing, except some that make small harmless-looking shifts. Because changes share cells, the evidence is
tangled the way it is in real systems: a harmless change that overlaps the culprit sees the culprit's effect too.

Hard cases the simulator makes on purpose:
  - decoys: harmless changes made after the culprit, so "most recent change" blames the wrong one
  - big harmless changes that touch many cells
  - weak culprits (small effect, low traffic) and canary culprits (live for 5 or 25 percent of traffic)
  - a second small harmful change near the real one
"""

from __future__ import annotations

import numpy as np

from .features import KINDS

N_CELLS = 14
LAB_VERSION = 1


def _counts(rng: np.random.Generator, total: np.ndarray, rate: np.ndarray) -> np.ndarray:
    return rng.binomial(total.astype(int), np.clip(rate, 0.0, 0.99))


def incident(seed: int, decoy_rate: float = 0.55) -> dict:
    """One simulated incident: candidates with evidence, and the index of the true cause."""
    rng = np.random.default_rng(seed)
    metric = "block_rate" if rng.random() < 0.7 else "slow_calls"
    volume = float(rng.uniform(150, 2500))  # calls per minute across the environment
    share = rng.dirichlet(np.ones(N_CELLS) * 0.8)
    base = rng.uniform(0.01, 0.09, N_CELLS)
    pre_minutes, post_minutes = 60.0, float(rng.uniform(6, 20))

    n_cand = int(rng.integers(4, 13))
    kinds = rng.choice(KINDS, n_cand, p=[0.5, 0.12, 0.17, 0.14, 0.07])
    # Each change touches one to six cells. Policy changes tend to be narrower than deploys.
    cells = []
    for k in kinds:
        width = int(rng.integers(1, 4 if k == "policy_version" else 7))
        cells.append(rng.choice(N_CELLS, width, replace=False))
    culprit = int(rng.integers(n_cand))

    # Time of each change, in minutes before the anomaly started.
    minutes_before = rng.uniform(3, 118, n_cand)
    culprit_lag = float(rng.uniform(3, 118))  # same range as every other change, so age alone says nothing
    minutes_before[culprit] = culprit_lag
    # Decoys: in half of the incidents force one or two harmless changes to land after the culprit.
    if rng.random() < decoy_rate and n_cand > 2:
        others = [i for i in range(n_cand) if i != culprit]
        for i in rng.choice(others, size=min(len(others), int(rng.integers(1, 3))), replace=False):
            minutes_before[i] = rng.uniform(1.5, max(2.0, culprit_lag - 0.5))
    rollout = np.where(rng.random(n_cand) < 0.45, rng.choice([5.0, 25.0, 50.0], n_cand), 100.0)

    # The culprit's effect. Some are weak on purpose.
    strength = rng.choice([0.5, 1.0, 2.0], p=[0.25, 0.45, 0.30])
    delta = float(rng.uniform(0.03, 0.12) * strength)
    effect = np.zeros(N_CELLS)
    effect[cells[culprit]] += delta * (rollout[culprit] / 100.0)
    # Sometimes a second, smaller harmful change adds to the mess. The larger one is the culprit.
    if rng.random() < 0.25 and n_cand > 2:
        j = int(rng.choice([i for i in range(n_cand) if i != culprit]))
        effect[cells[j]] += delta * 0.35 * (rollout[j] / 100.0)
    # Harmless changes drift a little in both directions, which is what real traffic does.
    drift = np.zeros(N_CELLS)
    for i in range(n_cand):
        if i != culprit and rng.random() < 0.3:
            drift[cells[i]] += rng.normal(0, 0.006)

    pre_total = share * volume * pre_minutes
    post_total = share * volume * post_minutes
    pre_bad = _counts(rng, pre_total, base)
    post_bad = _counts(rng, post_total, base + effect + drift)

    cands = []
    for i in range(n_cand):
        mask = np.zeros(N_CELLS, dtype=bool)
        mask[cells[i]] = True
        overlap = sum(1 for j in range(n_cand) if j != i and mask[cells[j]].any())
        cands.append({
            "id": f"ch_{i}", "kind": str(kinds[i]), "label": f"{kinds[i]} {i}",
            "changed_minutes_before": float(minutes_before[i]),
            "rollout_pct": float(rollout[i]),
            "slice": {"pre_total": float(pre_total[mask].sum()), "pre_bad": float(pre_bad[mask].sum()),
                      "post_total": float(post_total[mask].sum()), "post_bad": float(post_bad[mask].sum())},
            "rest": {"pre_total": float(pre_total[~mask].sum()), "pre_bad": float(pre_bad[~mask].sum()),
                     "post_total": float(post_total[~mask].sum()), "post_bad": float(post_bad[~mask].sum())},
            "overlap": overlap,
        })
    return {"seed": seed, "metric": metric, "candidates": cands, "culprit": culprit, "lab_version": LAB_VERSION}


def dataset(first_seed: int, n: int, decoy_rate: float = 0.55) -> list[dict]:
    return [incident(first_seed + i, decoy_rate) for i in range(n)]
