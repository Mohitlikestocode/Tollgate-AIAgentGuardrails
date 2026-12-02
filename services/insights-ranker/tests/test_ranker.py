import json
import threading
import urllib.error
import urllib.request

import numpy as np
import pytest
from tollgate_ranker import rank, serve, sim
from tollgate_ranker.features import NAMES, featurize


@pytest.fixture(scope="module")
def model(tmp_path_factory):
    m = rank.train(n_train=500, n_val=100, rounds=150)
    path = tmp_path_factory.mktemp("rk") / "ranker.txt"
    m.save_model(str(path))
    return m, path


def test_lab_is_reproducible_and_labelled():
    a, b = sim.incident(42), sim.incident(42)
    assert a == b
    assert 0 <= a["culprit"] < len(a["candidates"])
    assert a["metric"] in ("block_rate", "slow_calls")
    assert sim.incident(43) != a


def test_features_shape_and_recency_rank():
    inc = sim.incident(7)
    x = featurize(inc["candidates"])
    assert x.shape == (len(inc["candidates"]), len(NAMES))
    ranks_col = x[:, NAMES.index("recency_rank")]
    assert sorted(ranks_col) == list(range(1, len(ranks_col) + 1))
    most_recent = int(np.argmin([c["changed_minutes_before"] for c in inc["candidates"]]))
    assert ranks_col[most_recent] == 1


def test_ties_count_against_a_method():
    # A method that gives every candidate the same score must not look good.
    assert rank.ranks(np.zeros(8), 3) == 8


def test_ranker_beats_both_baselines_on_fresh_incidents(model):
    rep = rank.evaluate(model[0], n_test=150)
    assert rep["incidents"] == 150
    assert rep["ranker"]["top3"] > rep["most_recent_change"]["top3"] + 0.2
    assert rep["ranker"]["top1"] > rep["biggest_shift_in_own_calls"]["top1"]
    low, _ = rep["top3_gain_over_most_recent_95ci"]
    assert low > 0


def _post(srv, body, token=None):
    req = urllib.request.Request(f"http://127.0.0.1:{srv.server_address[1]}/v1/rank", data=json.dumps(body).encode())
    if token:
        req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, timeout=5) as r:
            return r.status, json.loads(r.read())
    except urllib.error.HTTPError as e:
        return e.code, json.loads(e.read())


def test_serving_ranks_and_rejects_bad_input(model):
    srv = serve.serve(model[1], "127.0.0.1:0", token="tk")
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    try:
        inc = sim.incident(901)
        body = {"metric": inc["metric"], "candidates": inc["candidates"]}
        assert _post(srv, body)[0] == 401
        st, out = _post(srv, body, "tk")
        assert st == 200 and len(out["suspects"]) == len(inc["candidates"])
        assert {s["id"] for s in out["suspects"]} == {c["id"] for c in inc["candidates"]}
        assert out["suspects"][0]["score"] >= out["suspects"][-1]["score"]
        assert all(s["reason"] for s in out["suspects"])
        bad = json.loads(json.dumps(body))
        bad["candidates"][0]["slice"]["post_bad"] = bad["candidates"][0]["slice"]["post_total"] + 1
        assert _post(srv, bad, "tk")[0] == 400
        assert _post(srv, {"metric": "x", "candidates": []}, "tk")[0] == 400
        bad2 = json.loads(json.dumps(body))
        bad2["candidates"][0]["kind"] = "mystery"
        assert _post(srv, bad2, "tk")[0] == 400
        bad3 = json.loads(json.dumps(body))
        bad3["candidates"][0]["changed_minutes_before"] = float("nan")
        assert _post(srv, bad3, "tk")[0] == 400
    finally:
        srv.shutdown()
