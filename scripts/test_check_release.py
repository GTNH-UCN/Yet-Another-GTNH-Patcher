"""公开产物不可覆盖，检查失败不能伪装成未发布。"""

import hashlib
import io
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import tempfile
import textwrap
import unittest
from urllib.error import HTTPError, URLError
import zipfile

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

    @unittest.skipUnless(all(shutil.which(tool) for tool in ("bash", "tar", "sha256sum")),
                         "发布打包验证需要 Bash、tar 和 sha256sum")
    def test_packaging_and_upload_keep_versioned_names_and_matching_bytes(self):
        workflow = (Path(__file__).resolve().parents[1] / ".github/workflows/release.yml").read_text(encoding="utf-8")
        build_step = workflow.split("- name: Build multi-platform artifacts\n", 1)[1].split("\n      - name:", 1)[0]
        script = textwrap.dedent(build_step.split("        run: |\n", 1)[1])
        upload_step = workflow.split("- name: Upload release assets to draft\n", 1)[1].split("\n      - name:", 1)[0]
        upload_paths = upload_step.split("          files: |\n", 1)[1].splitlines()
        for tag in ("v2.0.1", "v2.0.1-rc.1+build.2"):
            with self.subTest(tag=tag), tempfile.TemporaryDirectory(prefix="yagp-release-test-") as directory:
                root = Path(directory)
                commands = root / "commands"
                commands.mkdir()

                def stub(name, source):
                    executable = commands / name
                    executable.write_text(f"#!{sys.executable}\n" + textwrap.dedent(source), encoding="utf-8")
                    executable.chmod(0o755)

                # 用四个可区分的小文件代替编译；执行工作流本身的打包和摘要命令。
                stub("go", '''
                    import os
                    from pathlib import Path
                    import sys
                    output = Path(sys.argv[sys.argv.index("-o") + 1])
                    output.write_bytes((os.environ["GOOS"] + "/" + os.environ["GOARCH"]).encode("utf-8"))
                ''')
                if not shutil.which("zip"):
                    # 本机没有 zip 时提供同一调用接口；CI 优先使用真正的 zip。
                    stub("zip", '''
                        import sys
                        import zipfile
                        assert len(sys.argv) == 4 and sys.argv[1] == "-9"
                        with zipfile.ZipFile(sys.argv[2], "x", zipfile.ZIP_DEFLATED) as archive:
                            archive.write(sys.argv[3], sys.argv[3])
                    ''')
                environment = dict(os.environ, PATH=str(commands) + os.pathsep + os.environ["PATH"],
                                   RELEASE_TAG=tag, RELEASE_VERSION=tag[1:], RELEASE_COMMIT="test",
                                   RELEASE_BUILD_TIME="test")
                subprocess.run(["bash", "-e", "-o", "pipefail", "-c", script], cwd=root, env=environment,
                               stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=True)
                prefix = f"yagp-{tag}-"
                binaries = {prefix + platform + extension for platform, extension in
                            (("windows-amd64", ".exe"), ("windows-arm64", ".exe"),
                             ("linux-amd64", ""), ("linux-arm64", ""))}
                archives = {prefix + platform + extension for platform, extension in
                            (("windows-amd64", ".zip"), ("windows-arm64", ".zip"),
                             ("linux-amd64", ".tar.gz"), ("linux-arm64", ".tar.gz"))}
                checksum = prefix + "SHA256SUMS.txt"
                expected = binaries | archives | {checksum}
                self.assertEqual({path.name for path in (root / "dist").iterdir()}, expected)
                uploaded = {line.strip().replace("${{ steps.meta.outputs.tag }}", tag) for line in upload_paths}
                self.assertEqual(uploaded, {"dist/" + name for name in expected})
                sums = {}
                for line in (root / "dist" / checksum).read_text(encoding="utf-8").splitlines():
                    digest, name = line.split("  ", 1)
                    self.assertNotIn(name, sums)
                    self.assertEqual(digest, hashlib.sha256((root / "dist" / name).read_bytes()).hexdigest())
                    sums[name] = digest
                self.assertEqual(set(sums), binaries | archives)
                for name in archives:
                    path = root / "dist" / name
                    if name.endswith(".zip"):
                        binary = name.removesuffix(".zip") + ".exe"
                        with zipfile.ZipFile(path) as archive:
                            self.assertEqual(archive.namelist(), [binary])
                            self.assertEqual(archive.read(binary), (root / "dist" / binary).read_bytes())
                    else:
                        binary = name.removesuffix(".tar.gz")
                        with tarfile.open(path, "r:gz") as archive:
                            self.assertEqual(archive.getnames(), [binary])
                            self.assertEqual(archive.extractfile(binary).read(), (root / "dist" / binary).read_bytes())


if __name__ == "__main__":
    unittest.main(verbosity=2)
