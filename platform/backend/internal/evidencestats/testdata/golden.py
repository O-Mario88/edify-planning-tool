"""Writes golden.json: what SciPy answers for made-up samples, for
evidencestats to agree with. Run by hand: python golden.py > golden.json"""

import json
import random

from scipy import stats

rng = random.Random(20261226)


def sample(n, tied, shift=0.0):
    if tied:
        return [round(rng.uniform(-2, 4) + shift, 0) for _ in range(n)]
    return [rng.uniform(-2, 4) + shift for _ in range(n)]


ranks, linear = [], []
for a, b, tied, shift in [
    (8, 8, False, 0),
    (8, 8, False, 3),
    (8, 40, False, 1),
    (60, 8, False, -1),
    (8, 9, True, 0),
    (9, 9, False, 0.5),
    (25, 60, True, 0.4),
    (120, 300, True, 0),
    (300, 120, False, 0.2),
    (8, 1500, False, 1.2),
]:
    x, y = sample(a, tied, shift), sample(b, tied)
    ranks.append({"x": x, "y": y, "p": float(stats.mannwhitneyu(x, y).pvalue)})
for n, slope in [(10, 0), (12, 1), (40, 0.2), (300, 0.05), (300, 0)]:
    x = [float(rng.randint(0, 6)) for _ in range(n)]
    y = [slope * v + rng.gauss(0, 1) for v in x]
    r = stats.pearsonr(x, y)
    linear.append({"x": x, "y": y, "r": float(r.statistic), "p": float(r.pvalue)})
print(json.dumps({"ranks": ranks, "linear": linear}))
