"""只读检查目标 Release，公开后禁止重发，未完成的 draft 可继续。"""

from __future__ import annotations

import argparse
import json
import os
from urllib.error import HTTPError
from urllib.parse import quote
from urllib.request import Request, urlopen


def check_release(api_url: str, repository: str, tag: str, token: str, opener=urlopen) -> None:
    endpoint = f"{api_url.rstrip('/')}/repos/{repository}/releases/tags/{quote(tag, safe='')}"
    headers = {"Accept": "application/vnd.github+json", "User-Agent": "YAGP-release-check"}
    if token:
        headers["Authorization"] = f"Bearer {token}"
    try:
        with opener(Request(endpoint, headers=headers), timeout=30) as response:
            if response.status != 200:
                raise ValueError(f"检查 Release 返回 HTTP {response.status}")
            body = response.read((1 << 20) + 1)
    except HTTPError as error:
        if error.code == 404:
            error.close()
            return
        error.close()
        raise ValueError(f"检查 Release 返回 HTTP {error.code}，停止发布") from error
    if len(body) > 1 << 20:
        raise ValueError("Release 元数据超过大小限制")
    data = json.loads(body)
    if (not isinstance(data, dict) or type(data.get("draft")) is not bool
            or data.get("tag_name") != tag):
        raise ValueError("Release 元数据无效")
    if not data["draft"]:
        raise ValueError("该 Release 已公开，禁止覆盖；升级策略请通过单独审阅的 version.json 提交调整")


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--tag", required=True)
    args = parser.parse_args()
    try:
        check_release(os.environ.get("GITHUB_API_URL", "https://api.github.com"),
                      os.environ["GITHUB_REPOSITORY"], args.tag,
                      os.environ.get("GH_TOKEN", ""))
    except (OSError, ValueError, KeyError) as error:
        parser.exit(1, f"发布检查失败: {error}\n")


if __name__ == "__main__":
    main()
