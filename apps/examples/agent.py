#!/usr/bin/env python3
"""Stands in for a coding agent, under the name claude. It has no model and no network.

It reads from the last argument which file it has to write, as an agent would, and writes
the review beside it that is about the code as it is: with the bug, without it, or with
everything that the issue asks for. When it is asked to check what the other reviewer found,
it confirms the one finding there is with its line."""
import json
import pathlib
import re
import signal
import sys

if sys.argv[1:2] == ["serve"]:
    # OpenCode starts a server of its own first. Nobody asks this one anything.
    print('{"url":"http://127.0.0.1:%s"}' % sys.argv[-1], flush=True)
    signal.pause()

task = sys.argv[-1]


def named(name):
    return json.loads(pathlib.Path(__file__).with_name(name).read_text())


def review_of(code):
    """The review of this version, with an answer to each point of the issue if there is one."""
    is_safe, is_done = "coupon?.amount" in code, "Math.max(0" in code
    review = named("done.json" if is_done else "fixed.json" if is_safe else "real.json")
    if any(pathlib.Path(".verdict/state").glob("*/context.json")):
        line = next(row for row in code.splitlines() if "return" in row).strip()
        evidence = {"path": "cart.js", "line": 6, "quote": line}
        review["spec_checks"] = [
            {"item": "A cart without a coupon keeps its total", "status": "met", "evidence": evidence}
            if is_safe
            else {"item": "A cart without a coupon keeps its total", "status": "violated", "evidence": evidence},
            {"item": "The total is never below zero", "status": "met", "evidence": evidence}
            if is_done
            else {
                "item": "The total is never below zero",
                "status": "unmet",
                "note": "A coupon that is larger than the cart gives a negative total.",
            },
        ]
    return review


if "Check only incoming candidates." in task:
    request = re.search(r"request (.+?)\. Candidate", task).group(1)
    answer = re.search(r"Write only (.+?)\. Work in", task).group(1)
    line = named("real.json")["findings"][0]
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
elif "fix phase" in task:
    shop = pathlib.Path("cart.js")
    shop.write_text(shop.read_text().replace("coupon.amount", "(coupon?.amount ?? 0)"))
    patch = re.search(r"^patch\.json: (.+)$", task, re.MULTILINE).group(1)
    pathlib.Path(patch).write_text(json.dumps({"verifyCmd": "node --test"}))
elif "drain.replies.json" in task:
    drafts = re.search(r"\S*drain\.replies\.json", task).group(0)
    plan = json.loads(pathlib.Path(drafts).with_name("drain.json").read_text())
    replies = [
        {
            "thread_id": thread["thread_id"],
            "waiting_comment_id": thread["waiting_comment_id"],
            "disposition": "answer",
            "body": "Not in the shop itself: the cart page calls total(items) without one.",
        }
        for thread in plan["pending"]
    ]
    answer = {"schema_version": "1", "plan_digest": plan["plan_digest"], "replies": replies}
    pathlib.Path(drafts).write_text(json.dumps(answer))
else:
    target = re.search(r"Write (\S+) FIRST with|Update (\S+) in place", task)
    path = target.group(1) or target.group(2)
    diff = next(pathlib.Path(".verdict/state").glob("*/full.diff")).read_text()
    review = review_of("\n".join(row[1:] for row in diff.splitlines() if row[:1] in "+ "))
    pathlib.Path(path).write_text(json.dumps(review))

if pathlib.Path(__file__).name == "claude" and "--output-format" in sys.argv:
    print(json.dumps({"type": "result", "result": "Done.", "total_cost_usd": 0.16}))
