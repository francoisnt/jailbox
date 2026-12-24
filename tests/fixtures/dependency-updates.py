#!/usr/bin/env python3
"""Local upstream releases, manifests and issue recorder."""

import json
import os
from pathlib import Path
import shutil
import signal
import sys
from urllib.parse import urlsplit

env = os.environ
args = sys.argv[1:]


def github():
    if args[:2] == ["label", "create"]:
        return
    if args[:2] != ["issue", "create"]:
        sys.exit(93)
    if env.get("GH_FAIL"):
        sys.exit(94)
    with open(env["GH_LOG"], "a") as log:
        for option in ("title", "body"):
            print(option.upper(), args[args.index("--" + option) + 1], file=log)


def curl():
    url = next(a for a in args if a.startswith("https://"))
    if env.get("FAIL_URL") and env["FAIL_URL"] in url:
        print("curl: (22) The requested URL returned error: 503", file=sys.stderr)
        sys.exit(22)
    host = urlsplit(url).hostname
    if host == "go.dev":
        with open(env["GO_LOOKUP_LOG"], "a") as f:
            print(url, file=f)
        return Path(env["GO_LISTING_FIXTURE"]).read_text().strip()
    if url.startswith("https://github.com/VSCodium/vscodium/releases/download/"):
        shutil.copyfile(env["CODIUM_ARCHIVE"], args[args.index("-o") + 1])
        return None
    if "/library/" in url:
        distro = url.split("/")[-1]
        scenario = env.get("MANIFESTS", "new")
        if distro == "alpine":
            scenario = env.get("ALPINE_MANIFEST", scenario)
        return {
            "alpine": {
                "new": "Tags: 20261121, edge\nTags: 3.25.2, 3.25, 3, latest",
                "current": "Tags: 3.24.4, 3.24, 3, latest",
                "older": "Tags: 3.23.8, 3.23, 3, latest",
                "ambiguous": "Tags: 3.25, 3.26, latest",
            },
            "debian": {
                "new": "Tags: forky, testing\nTags: trixie, 13.8, 13, latest",
                "current": "Tags: bookworm, 12.12, 12, latest",
            },
            "fedora": {
                "new": "Tags: 46, rawhide\nTags: 45, latest",
                "current": "Tags: 42, rawhide\nTags: 41, latest",
            },
        }[distro][scenario]
    service, response = {
        "api.github.com": ("github", '{"tag_name":"1.0.2"}'),
        "update.code.visualstudio.com": ("code", '{"productVersion":"1.1.0"}'),
        "marketplace.visualstudio.com": (
            "marketplace",
            '{"results":[{"extensions":[{"versions":['
            '{"version":"0.2.0","properties":[{"key":"Microsoft.VisualStudio.Code.PreRelease","value":"true"}]},'
            '{"version":"0.1.0"},{"version":"0.0.9"}]}]}]}',
        ),
        "open-vsx.org": ("openvsx", '{"version":"0.2.0"}'),
    }[host]
    if service == "marketplace":
        query = json.loads(args[args.index("-d") + 1])
        assert query["flags"] == 17
        assert query["filters"][0]["criteria"][0]["value"] == "ms-vscode-remote.remote-ssh"
    if service == "code" and "CODE_RESPONSE" in env:
        return env["CODE_RESPONSE"]
    if env.get("VERIFY_RETRIES"):
        assert "--retry-all-errors" in args and args[args.index("--retry-max-time") + 1] == "45"
        if env.get("FAIL_SERVICE") == service:
            print("curl: (22) The requested URL returned error: 403", file=sys.stderr)
            sys.exit(22)
        if env.get("BAD_SERVICE") == service:
            return "{}"
    return response


if Path(sys.argv[0]).name == "gh":
    github()
elif Path(sys.argv[0]).name == "git":
    if args[0] == "checkout" and env.get("INTERRUPT_CHECKOUT"):
        # The updater leads a private process group, as in a foreground terminal job.
        group = os.getpgrp()
        if group != os.getppid():
            sys.exit("expected a private updater process group")
        print("interrupting checkout", file=sys.stderr, flush=True)
        os.killpg(group, signal.SIGINT)
    os.execv(env["REAL_GIT"], [env["REAL_GIT"], *args])
elif (reply := curl()) is not None:
    print(reply)
