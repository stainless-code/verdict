#!/usr/bin/env python3
"""Stands in for GitHub, under the name gh. It opens no connection: it knows one pull
request of the shop, reads the change from the repository beside it, and keeps what is
"posted" in a file. Any call that it doesn't know ends the run."""
import json
import pathlib
import re
import subprocess
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
SHOP, STATE, CALLS = ROOT / "shop", ROOT / "github.json", ROOT / "calls"
URL = "https://github.com/acme/shop"
ARGS = sys.argv[1:]
CALL = " ".join(ARGS)
if "--hostname" in ARGS:
    del ARGS[ARGS.index("--hostname") : ARGS.index("--hostname") + 2]


def git(*words):
    result = subprocess.run(["git", *words], cwd=SHOP, check=True, capture_output=True)
    return result.stdout.decode()


def say(value):
    path = option("--jq") or ""
    if re.fullmatch(r"(\.\w+)+", path) and isinstance(value, dict):
        for key in path[1:].split("."):
            value = value[key]
    print(value if isinstance(value, str) else json.dumps(value))
    sys.exit(0)


def option(name):
    return ARGS[ARGS.index(name) + 1] if name in ARGS else None


state = json.loads(STATE.read_text())
if ARGS == ["pr", "checkout", str(state["number"])]:
    git("switch", "-q", "coupon")
    sys.exit(0)
NUMBER, ME = state["number"], "ada"
BASE, HEAD = git("rev-parse", "main").strip(), git("rev-parse", "coupon").strip()
ISSUE = (SHOP / "issue.md").read_text()
ISSUE_TITLE, ISSUE_BODY = ISSUE.removeprefix("# ").split("\n", 1)


def commits():
    lines = git("log", "--reverse", "--format=%H%x09%s", f"{BASE}..{HEAD}").splitlines()
    return [
        {"oid": oid, "messageHeadline": subject, "messageBody": "", "authors": []}
        for oid, subject in (line.split("\t") for line in lines)
    ]


def files():
    rows = [row.split("\t") for row in git("diff", "--numstat", BASE, HEAD).splitlines()]
    return [{"path": p, "additions": int(a), "deletions": int(d)} for a, d, p in rows]


def view():
    return {
        "number": NUMBER,
        "title": "Take a coupon off the total",
        "body": state["body"],
        "baseRefName": "main",
        "headRefName": "coupon",
        "baseRefOid": BASE,
        "headRefOid": HEAD,
        "author": {"login": "mira", "is_bot": False},
        "labels": [],
        "url": f"{URL}/pull/{NUMBER}",
        "commits": commits(),
        "files": files(),
        "additions": sum(f["additions"] for f in files()),
        "deletions": sum(f["deletions"] for f in files()),
        "changedFiles": len(files()),
        "reviews": [],
        "reviewDecision": "",
        "comments": [],
        "state": "OPEN",
        "mergedAt": None,
        "isDraft": state["draft"],
        "mergeable": "MERGEABLE",
        "mergeStateStatus": "CLEAN",
        "isCrossRepository": False,
        "headRepository": {"name": "shop"},
        "headRepositoryOwner": {"login": "acme"},
        "statusCheckRollup": [
            {
                "__typename": "CheckRun",
                "name": check["name"],
                "status": "COMPLETED" if check["bucket"] != "pending" else "IN_PROGRESS",
                "conclusion": {"pass": "SUCCESS", "fail": "FAILURE"}.get(check["bucket"], ""),
            }
            for check in state["checks"]
        ],
    }


def page(name, nodes):
    pages = {"hasNextPage": False, "endCursor": None}
    found = {name: {"totalCount": len(nodes), "pageInfo": pages, "nodes": nodes}}
    return {"data": {"repository": {"pullRequest": found}, "viewer": {"login": ME}}}


def comment(body, who=ME):
    state["comments"] += 1
    number = state["comments"]
    return {
        "id": f"PRRC_{number}",
        "databaseId": number,
        "author": {"__typename": "User", "login": who},
        "body": body,
        "createdAt": f"2026-12-30T10:{number % 60:02}:00Z",
        "url": f"{URL}/pull/{NUMBER}#discussion_r{number}",
        "viewerDidAuthor": who == ME,
    }


def save():
    STATE.write_text(json.dumps(state, indent=2))


def sent():
    where = option("--input")
    if where == "-":
        return json.loads(sys.stdin.read())
    if where:
        return json.loads(pathlib.Path(where).read_text())
    fields = [ARGS[i + 1] for i, word in enumerate(ARGS) if word in ("-f", "-F", "--field")]
    return dict(field.split("=", 1) for field in fields)


def review(body):
    state["reviews"].append(body)
    for item in body.get("comments", []):
        first = comment(item["body"])
        state["threads"].append(
            {
                "id": f"PRRT_{first['databaseId']}",
                "isResolved": False,
                "isOutdated": False,
                "path": item["path"],
                "line": item["line"],
                "startLine": item.get("start_line"),
                "diffSide": item.get("side", "RIGHT"),
                "comments": {"totalCount": 1, "nodes": [first]},
            }
        )
    save()
    number = 9000 + len(state["reviews"])
    return {
        "id": number,
        "node_id": f"PRR_{number}",
        "html_url": f"{URL}/pull/{NUMBER}#pullrequestreview-{number}",
        "state": "COMMENTED",
        "commit_id": HEAD,
        "user": {"login": ME},
        "body": body.get("body", ""),
    }


def rest(path):
    pull = f"repos/acme/shop/pulls/{NUMBER}"
    writes = "POST" in ARGS or (option("--input") and "GET" not in ARGS)
    if path == "user":
        head = "HTTP/2.0 200 OK\nX-Oauth-Scopes: repo\n\n" if "--include" in ARGS else ""
        return head + json.dumps({"login": ME}) if head else {"login": ME}
    if path == "rate_limit":
        return {"resources": {"core": {"remaining": 4999}}}
    if path == f"{pull}/reviews":
        if writes:
            return review(sent())
        return [
            {
                "id": 9001 + at,
                "user": {"login": ME},
                "body": body.get("body", ""),
                "state": "COMMENTED",
                "commit_id": body.get("commit_id"),
                "submitted_at": "2026-12-30T10:00:00Z",
                "html_url": f"{URL}/pull/{NUMBER}#pullrequestreview-{9001 + at}",
            }
            for at, body in enumerate(state["reviews"])
        ]
    if path == f"{pull}/comments":
        return [
            {
                "id": item["databaseId"],
                "path": thread["path"],
                "line": thread["line"],
                "side": thread["diffSide"],
                "user": {"login": item["author"]["login"]},
                "body": item["body"],
                "created_at": item["createdAt"],
                "html_url": item["url"],
                "commit_id": HEAD,
                "reactions": {"+1": 0, "-1": 0},
            }
            for thread in state["threads"]
            for item in thread["comments"]["nodes"]
        ]
    reply = re.fullmatch(re.escape(pull) + r"/comments/(\d+)/replies", path)
    if reply:
        answer = comment(sent()["body"])
        for thread in state["threads"]:
            if any(str(c["databaseId"]) == reply[1] for c in thread["comments"]["nodes"]):
                thread["comments"]["nodes"].append(answer)
                thread["comments"]["totalCount"] += 1
        save()
        return {**answer, "id": answer["databaseId"], "html_url": answer["url"]}
    if path.endswith("/reactions"):
        return []
    if path == pull:
        body = {"state": "open", "merged_at": None, "head": {"sha": HEAD}, "number": NUMBER}
        head = 'HTTP/2.0 200 OK\nETag: "1"\n\n' if "--include" in ARGS else ""
        return head + json.dumps(body) if head else body
    if path == "repos/acme/shop/issues/7":
        return {"number": 7, "title": ISSUE_TITLE, "body": ISSUE_BODY.strip(), "html_url": f"{URL}/issues/7"}
    if path.startswith("repos/acme/shop/issues/") and path.endswith("/comments"):
        return []
    compare = re.fullmatch(r"repos/acme/shop/compare/(\w+)\.\.\.(\w+)", path)
    if compare:
        return git("diff", f"{compare[1]}...{compare[2]}")
    contents = re.fullmatch(r"repos/acme/shop/contents/(.*)", path)
    if contents:
        print("gh: Not Found (HTTP 404)", file=sys.stderr)
        sys.exit(1)
    return None


def graphql():
    query = next((word for word in ARGS if word.startswith("query=")), "")
    if "closingIssuesReferences" in query:
        issue = {
            "number": 7,
            "title": ISSUE_TITLE,
            "body": ISSUE_BODY.strip(),
            "url": f"{URL}/issues/7",
            "state": "OPEN",
            "repository": {"nameWithOwner": "acme/shop"},
        }
        return page("closingIssuesReferences", [issue] if "Fixes #7" in state["body"] else [])
    if "resolveReviewThread" in query:
        named = [w.split("=", 1)[1] for w in ARGS if w.split("=", 1)[-1].startswith("PRRT_")]
        for thread in state["threads"]:
            if thread["id"] in named:
                thread["isResolved"] = True
        save()
        return {"data": {"resolveReviewThread": {"thread": {"id": named[0], "isResolved": True}}}}
    if "reviewThreads" in query:
        return page("reviewThreads", state["threads"])
    return None


answer = None
if ARGS == ["--version"]:
    answer = "gh version 2.83.0"
elif ARGS[:2] == ["auth", "status"]:
    answer = "github.com\n  Logged in to github.com account ada (keyring)"
elif ARGS[:2] == ["pr", "view"] and option("--json"):
    fields = {field: view()[field] for field in option("--json").split(",")}
    if option("--jq") and "files" in fields:
        answer = "\n".join(
            f"{f['path']} (+{f['additions']}/-{f['deletions']})" for f in fields["files"]
        )
    else:
        answer = fields
elif ARGS[:2] == ["pr", "diff"]:
    answer = git("diff", BASE, HEAD).rstrip("\n")
elif ARGS[:2] == ["pr", "checks"]:
    answer = [{**c, "state": c["bucket"].upper()} for c in state["checks"]]
elif ARGS[:2] == ["pr", "list"]:
    keys = option("--json").split(",")
    answer = [{key: view()[key] for key in keys}] if "--head=coupon" in ARGS else []
elif ARGS[:2] == ["api", "graphql"]:
    answer = graphql()
elif ARGS[:1] == ["api"]:
    paths = [w for w in ARGS[1:] if re.match(r"user$|rate_limit$|repos/", w)]
    answer = rest(paths[0].split("?")[0]) if paths else None

if answer is None:
    with CALLS.open("a") as calls:
        calls.write(f"gh {CALL}\n")
    print(f"gh: this stand-in doesn't know: {CALL}", file=sys.stderr)
    sys.exit(97)
say(answer)
