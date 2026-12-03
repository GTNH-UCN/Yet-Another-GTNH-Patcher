"""公开产物不可覆盖，检查失败不能伪装成未发布。"""

import io
import json
from pathlib import Path
import unittest
from urllib.error import HTTPError, URLError

from check_release import check_release


class Response(io.BytesIO):
    status = 200


class ReleaseChecks(unittest.TestCase):
    def check(self, body):
        def request(req, timeout):
            self.assertEqual(timeout, 30)
            self.assertEqual(req.get_header("Authorization"), "Bearer test-token")
            self.assertEqual(req.full_url, "https://api.github.com/repos/owner/repo/releases/tags/v2.0.1%2Bbuild")
            return Response(body)
        check_release("https://api.github.com", "owner/repo", "v2.0.1+build", "test-token", request)

    def test_missing_and_draft_are_allowed(self):
        def missing(req, timeout):
            raise HTTPError(req.full_url, 404, "not found", {}, None)
        check_release("https://api.github.com", "owner/repo", "v2.0.1", "", missing)
        self.check(b'{"draft":true,"tag_name":"v2.0.1+build"}')

    def test_public_or_malformed_release_is_rejected(self):
        for body in (b'{"draft":false,"tag_name":"v2.0.1+build"}', b"null", b"[]", b"<html>",
                     b'{"draft":"true","tag_name":"v2.0.1+build"}', b'{"draft":true}',
                     b'{"draft":true,"tag_name":"v1.0.0"}', b" " * ((1 << 20) + 1)):
            with self.subTest(body=body[:60]), self.assertRaises(ValueError):
                self.check(body)

    def test_transport_and_non404_errors_cannot_pass(self):
        for code in (401, 403, 429, 500, 502):
            def fail(req, timeout):
                raise HTTPError(req.full_url, code, "failed", {}, None)
            with self.subTest(code=code), self.assertRaises(ValueError):
                check_release("https://api.github.com", "owner/repo", "v2.0.1", "", fail)
        def offline(req, timeout):
            raise URLError("offline")
        with self.assertRaises(URLError):
            check_release("https://api.github.com", "owner/repo", "v2.0.1", "", offline)

    def test_publication_between_checks_is_rejected(self):
        for draft in (True, False):
            body = json.dumps({"draft": draft, "tag_name": "v2.0.1+build"}).encode("utf-8")
            if draft:
                self.check(body)
            else:
                with self.assertRaisesRegex(ValueError, "已公开"):
                    self.check(body)

    def test_workflow_pins_jobs_and_checks_before_publish(self):
        workflow = (Path(__file__).resolve().parents[1] / ".github/workflows/release.yml").read_text(encoding="utf-8")
        self.assertEqual(workflow.count("ref: ${{ needs.preflight.outputs.sha }}"), 2)
        self.assertEqual(workflow.count('python3 scripts/check_release.py --tag "$RELEASE_TAG"'), 2)
        self.assertNotIn('default: "v1.0.0"', workflow)
        self.assertIn("cancel-in-progress: false", workflow)
        self.assertIn("python3 scripts/test_check_release.py", workflow)
        self.assertLess(workflow.index("Check published release before upload"), workflow.index("uses: softprops/action-gh-release"))
        self.assertIn("draft: true", workflow)
        self.assertLess(workflow.index("uses: softprops/action-gh-release"), workflow.index("Publish completed draft"))
        self.assertLess(workflow.index("Publish completed draft"), workflow.index("Update version.json on main"))


if __name__ == "__main__":
    unittest.main(verbosity=2)
