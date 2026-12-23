"""Resolve the release tag and wait for the sole trusted verification producer."""
import json
import os
import re
import subprocess
import time


def api(path):
    repo = os.environ["GITHUB_REPOSITORY"]
    return json.loads(subprocess.check_output(
        ["gh", "api", f"repos/{repo}/{path}"], timeout=45))


def resolve(tag):
    if not re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+([-+.][0-9A-Za-z.-]+)*", tag):
        raise ValueError("invalid release tag")
    sha = api(f"commits/refs/tags/{tag}")["sha"]
    if not re.fullmatch("[0-9a-f]{40}", sha):
        raise ValueError("expected full commit SHA")
    return sha


def latest(sha):
    # Dispatch uses the trusted workflow on main, but may test an older commit.
    # Never accept a PR, another workflow, or a run from a fork.
    for page in range(1, 11):
        runs = api("actions/workflows/verify.yml/runs?branch=main"
                   f"&per_page=100&page={page}")["workflow_runs"]
        for run in runs:
            if (run["head_branch"] == "main"
                    and (run.get("head_repository") or {}).get("full_name") == os.environ["GITHUB_REPOSITORY"]
                    and run["display_title"] == f"verify {sha}"
                    and (run["event"] == "workflow_dispatch"
                         or (run["event"] == "push" and run["head_sha"] == sha))):
                return run
        if len(runs) < 100:
            break
    return None


def wait_for_verification(sha, attempts=120):
    for attempt in range(attempts):
        run = latest(sha)
        if run is None:
            if attempt >= 3:
                raise RuntimeError(f"Missing verification. Run gh workflow run verify.yml --ref main -f sha={sha}")
        elif run["status"] == "completed":
            if run["conclusion"] != "success":
                raise RuntimeError(f"Verification failed. See {run['html_url']}")
            run_id = run["id"]
            # A successful workflow with a skipped test job is insufficient.
            jobs = api(f"actions/runs/{run_id}/jobs?filter=latest")["jobs"]
            passed = {j["name"] for j in jobs if j["conclusion"] == "success"}
            required = {f"browser-and-backend {sha}", f"macos-desktop {sha}"}
            if not required.issubset(passed):
                raise RuntimeError("Incomplete verification for " + sha)
            return run_id
        else:
            print("Waiting for", run["html_url"], flush=True)
        time.sleep(20)
    raise TimeoutError("Verification still pending for " + sha)


def main():
    tag = os.environ["TAG"]
    sha = resolve(tag)
    if os.environ["GITHUB_EVENT_NAME"] == "release" and sha != os.environ["GITHUB_SHA"]:
        raise RuntimeError("Release tag moved")
    run_id = wait_for_verification(sha)
    artifacts = api(f"actions/runs/{run_id}/artifacts?name=web-{sha}")["artifacts"]
    web = any(a["name"] == f"web-{sha}" and not a["expired"] for a in artifacts)
    if resolve(tag) != sha:
        raise RuntimeError("Tag changed during verification")
    print(f"{tag} = {sha}, verified by run {run_id}, reuse frontend: {web}")
    with open(os.environ["GITHUB_OUTPUT"], "a", encoding="utf-8") as output:
        print(f"sha={sha}", f"run_id={run_id}", f"web={str(web).lower()}", sep="\n", file=output)


if __name__ == "__main__":
    main()
