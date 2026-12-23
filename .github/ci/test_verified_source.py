"""Test the release gate with deterministic GitHub REST responses."""
import os
import tempfile
import unittest
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from unittest.mock import patch

import verified_source as gate

SHA = "a" * 40
OLD = "b" * 40
REPO = "owner/Slate"
TAG = "v1.2.3"


def run(**overrides):
    return dict({"head_branch": "main", "event": "push", "id": 42,
                 "display_title": f"verify {SHA}", "head_sha": SHA,
                 "html_url": "https://example.invalid/42",
                 "head_repository": {"full_name": REPO},
                 "status": "completed", "conclusion": "success"}, **overrides)


class GateTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.output = Path(tmp.name) / "output"
        for mock in (patch.dict(os.environ, GITHUB_REPOSITORY=REPO, GITHUB_EVENT_NAME="release",
                                GITHUB_SHA=SHA, GITHUB_OUTPUT=str(self.output), TAG=TAG),
                     patch.object(gate.time, "sleep"), patch.object(gate, "api", self.api)):
            mock.start()
            self.addCleanup(mock.stop)
        self.runs = [run()]
        self.jobs = [{"name": f"{name} {SHA}", "conclusion": "success"}
                     for name in ("browser-and-backend", "macos-desktop")]
        self.artifacts = [{"name": f"web-{SHA}", "expired": False}]
        self.tag = SHA

    def api(self, path):
        if path == f"commits/refs/tags/{TAG}":
            return {"sha": self.tag}
        if path.startswith("actions/workflows/verify.yml/runs?branch=main&"):
            return {"workflow_runs": self.runs}
        if path == "actions/runs/42/jobs?filter=latest":
            return {"jobs": self.jobs}
        if path == f"actions/runs/42/artifacts?name=web-{SHA}":
            return {"artifacts": self.artifacts}
        self.fail("unexpected API call " + path)

    def test_missing_wrong_sha_fork_pr_and_branch(self):
        self.runs = [run(head_sha=OLD), run(event="pull_request"), run(head_branch="dev"),
                     run(head_repository={"full_name": "fork/Slate"}),
                     run(event="workflow_dispatch", display_title=f"verify {OLD}")]
        with self.assertRaisesRegex(RuntimeError, "Missing verification"):
            gate.main()
        self.assertFalse(self.output.exists())

    def test_latest_failure_or_pending_blocks_even_with_previous_success(self):
        for result in ("failure", "cancelled", "timed_out", "skipped"):
            self.runs = [run(conclusion=result), run()]
            with self.assertRaises(RuntimeError):
                gate.main()
        for status in ("queued", "in_progress", "waiting"):
            self.runs = [run(status=status, conclusion=None), run()]
            with self.assertRaises(TimeoutError):
                gate.wait_for_verification(SHA, attempts=2)

    def test_incomplete_jobs(self):
        for job in ([], [{"name": f"macos-desktop {OLD}", "conclusion": "success"}],
                    [{"name": f"macos-desktop {SHA}", "conclusion": "skipped"}]):
            self.jobs = self.jobs[:1] + job
            with self.assertRaisesRegex(RuntimeError, "Incomplete"):
                gate.main()

    def test_release(self):
        gate.main()
        self.assertEqual(self.output.read_text(), f"sha={SHA}\nrun_id=42\nweb=true\n")

    def test_manual_repair_after_intel_retry(self):
        os.environ.update(GITHUB_EVENT_NAME="workflow_dispatch", GITHUB_SHA=OLD)
        self.runs = [run(event="workflow_dispatch", head_sha=OLD), run(conclusion="failure")]
        self.artifacts[0]["expired"] = True
        gate.main()
        self.assertIn(f"sha={SHA}\nrun_id=42\nweb=false", self.output.read_text())

    def test_moved_tag(self):
        self.tag = OLD
        with self.assertRaisesRegex(RuntimeError, "moved"):
            gate.main()
        with patch.object(gate, "resolve", side_effect=[SHA, OLD]):
            with self.assertRaisesRegex(RuntimeError, "changed"):
                gate.main()

    def test_two_releases_and_two_repairs_wait_for_one_producer(self):
        self.runs = [run(status="in_progress", conclusion=None)]
        def finish(_):
            self.runs = [run()]
        gate.time.sleep.side_effect = finish
        with ThreadPoolExecutor(4) as pool:
            ids = list(pool.map(gate.wait_for_verification, [SHA] * 4))
        self.assertEqual(ids, [42] * 4)
        self.assertTrue(gate.time.sleep.called)
