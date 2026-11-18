#!/usr/bin/env python3
"""Install checksum-pinned tools into this checkout, without global changes."""
import hashlib
import json
import os
from pathlib import Path
import platform
import subprocess
import tarfile
import tempfile
import urllib.request

ROOT = Path(__file__).resolve().parents[1]


def digest(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def fetch(item):
    cache = ROOT / ".cache"
    cache.mkdir(exist_ok=True)
    target = cache / item["sha256"]
    if target.exists() and digest(target) == item["sha256"]:
        return target
    fd, name = tempfile.mkstemp(prefix="download-", dir=cache)
    os.close(fd)
    staging = Path(name)
    try:
        print(f"download {item['url']}", flush=True)
        with urllib.request.urlopen(item["url"], timeout=60) as response, staging.open("wb") as out:
            while chunk := response.read(1024 * 1024):
                out.write(chunk)
        if digest(staging) != item["sha256"]:
            raise RuntimeError(f"SHA-256 mismatch: {item['url']}")
        staging.replace(target)
        return target
    finally:
        staging.unlink(missing_ok=True)


def main():
    if platform.system() != "Linux" or platform.machine() != "x86_64":
        raise RuntimeError("setup requires Linux amd64 (use WSL2 or the VM)")
    lock = json.loads((ROOT / "toolchain.lock.json").read_text())
    tools = ROOT / ".tools"
    tools.mkdir(exist_ok=True)
    go = tools / "go" / "bin" / "go"
    expected = f"go version go{lock['go']['version']} linux/amd64"
    actual = subprocess.check_output([go, "version"], text=True).strip() if go.exists() else ""
    if actual != expected:
        if (tools / "go").exists():
            raise RuntimeError("existing .tools/go version differs; move it aside before installing pinned toolchain")
        archive = fetch(lock["go"])
        with tempfile.TemporaryDirectory(prefix="go-stage-", dir=tools) as work:
            with tarfile.open(archive, "r:gz") as source:
                source.extractall(work, filter="data")
            Path(work, "go").rename(tools / "go")
    print(subprocess.check_output([go, "version"], text=True).strip())
    fetch(lock["busybox"])
    print("Pinned Go and BusyBox ready. No system packages or cgroups changed.")


if __name__ == "__main__":
    main()
