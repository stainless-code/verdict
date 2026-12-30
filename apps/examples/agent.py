#!/usr/bin/env python3
"""Stands in for a coding agent, under the name claude. It has no model and no network.

It reads from the last argument which file it has to write, as an agent would, and writes
one of the reviews beside it: of the change, or of the change without its bug. When it is asked to check what the other reviewer found,
it confirms the one finding there is with its line."""
import json
import pathlib
import re
import sys

task = sys.argv[-1]


def review_of(name):
    return json.loads(pathlib.Path(__file__).with_name(name).read_text())


if "Check only incoming candidates." in task:
    request = re.search(r"request (.+?)\. Candidate", task).group(1)
    answer = re.search(r"Write only (.+?)\. Work in", task).group(1)
    line = review_of("real.json")["findings"][0]
    rows = []
    for candidate in json.loads(pathlib.Path(request).read_text())["candidates"]:
        rows.append(
            {
                "sig": candidate["sig"],
                "verdict": "confirmed",
                "evidence": "The line does what the finding says.",
                "quote": {
                    "path": line["path"],
                    "side": "RIGHT",
                    "line": line["line"],
                    "text": line["quote"],
                },
            }
        )
    pathlib.Path(answer).write_text(json.dumps({"results": rows}))
else:
    target = re.search(r"Write (\S+) FIRST with|Update (\S+) in place", task)
    path = target.group(1) or target.group(2)
    is_fixed = "coupon?.amount" in pathlib.Path("cart.js").read_text()
    review = review_of("fixed.json" if is_fixed else "real.json")
    pathlib.Path(path).write_text(json.dumps(review))
