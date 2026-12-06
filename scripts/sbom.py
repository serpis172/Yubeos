#!/usr/bin/env python3
"""Write a CycloneDX 1.5 SBOM for the release artifacts to stdout.

The release workflow runs this instead of downloading a scanner: it reads the two lockfiles the build actually
uses (`go.mod` + `web/package-lock.json`), so it needs no network and cannot disagree with what was compiled.
Docs: docs/SECURITY.md §9, docs/RELEASE.md §6.
"""
from __future__ import annotations

import json
import os
import re
import subprocess
import sys
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
NAME = "yubeos"


def version() -> str:
    v = os.environ.get("VERSION") or os.environ.get("GITHUB_REF_NAME", "")
    if v:
        return v
    try:
        return subprocess.run(["git", "describe", "--tags", "--always", "--dirty"], cwd=ROOT,
                              capture_output=True, text=True, check=True).stdout.strip()
    except Exception:
        return "0.0.0-dev"


def purl_escape(s: str) -> str:
    return s.replace("@", "%40").replace(" ", "%20")


def go_components() -> list[dict]:
    out: list[dict] = []
    in_block = False
    for raw in (ROOT / "go.mod").read_text(encoding="utf-8").splitlines():
        line = raw.split("//", 1)[0].strip()
        if not line:
            continue
        if line.startswith("require ("):
            in_block = True
            continue
        if in_block and line == ")":
            in_block = False
            continue
        if line.startswith("require "):
            line = line[len("require "):].strip()
        elif not in_block:
            continue
        parts = line.split()
        if len(parts) < 2:
            continue
        module, ver = parts[0], parts[1]
        out.append(component(module, ver, "golang", f"pkg:golang/{module}@{ver}"))
    return out


def npm_components() -> list[dict]:
    lock = ROOT / "web" / "package-lock.json"
    if not lock.exists():
        return []
    data = json.loads(lock.read_text(encoding="utf-8"))
    out: list[dict] = []
    for path, meta in (data.get("packages") or {}).items():
        if not path.startswith("node_modules/") or not isinstance(meta, dict):
            continue
        name, ver = meta.get("name"), meta.get("version")
        if not name:
            name = path[len("node_modules/"):]
            # A nested dependency's key is `node_modules/a/node_modules/b`; the last segment is the name.
            if "/node_modules/" in name:
                name = name.rsplit("/node_modules/", 1)[1]
        if not name or not ver:
            continue
        out.append(component(name, ver, "npm", f"pkg:npm/{purl_escape(name)}@{ver}"))
    return out


def component(name: str, ver: str, ecosystem: str, purl: str) -> dict:
    return {
        "type": "library",
        "name": name,
        "version": ver,
        "purl": purl,
        "properties": [{"name": "yubeos:ecosystem", "value": ecosystem}],
    }


def main() -> int:
    components = go_components() + npm_components()
    # Deterministic order and no duplicates (a module can appear as both direct and indirect after an edit).
    unique: dict[str, dict] = {c["purl"]: c for c in components}
    epoch = os.environ.get("SOURCE_DATE_EPOCH")
    ts = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(int(epoch) if epoch else time.time()))
    bom = {
        "bomFormat": "CycloneDX",
        "specVersion": "1.5",
        "version": 1,
        "metadata": {
            "timestamp": ts,
            "tools": [{"vendor": "Yubeos", "name": "scripts/sbom.py", "version": "1"}],
            "component": {"type": "application", "name": NAME, "version": version()},
        },
        "components": [unique[k] for k in sorted(unique)],
    }
    json.dump(bom, sys.stdout, indent=2, sort_keys=True)
    sys.stdout.write("\n")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
