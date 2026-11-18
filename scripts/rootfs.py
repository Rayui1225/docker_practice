#!/usr/bin/env python3
"""Build and verify a deterministic static BusyBox fixture."""
import argparse
import json
import os
from pathlib import Path
import shutil
import struct
import subprocess
import tempfile

from setup import ROOT, digest

APPLETS = ("sh", "echo", "cat", "sleep", "ps", "hostname", "ls")


def validate_binary(binary, expected):
    if digest(binary) != expected:
        raise RuntimeError("BusyBox SHA-256 mismatch; refusing to publish rootfs")
    with binary.open("rb") as stream:
        data = stream.read()
    if len(data) < 64 or data[:6] != b"\x7fELF\x02\x01" or struct.unpack_from("<H", data, 18)[0] != 62:
        raise RuntimeError("BusyBox must be little-endian ELF64 amd64")
    phoff = struct.unpack_from("<Q", data, 32)[0]
    size, count = struct.unpack_from("<HH", data, 54)
    if size < 56 or phoff + count * size > len(data):
        raise RuntimeError("invalid ELF program header table")
    if any(struct.unpack_from("<I", data, phoff + i * size)[0] in (2, 3) for i in range(count)):
        raise RuntimeError("BusyBox must be static (no PT_DYNAMIC or PT_INTERP)")


def manifest(root):
    entries = []
    for path in sorted(root.rglob("*")):
        rel = str(path.relative_to(root))
        if rel == "manifest.json":
            continue
        if path.is_symlink():
            target = os.readlink(path)
            if target != "busybox" or rel not in {f"bin/{name}" for name in APPLETS}:
                raise RuntimeError(f"unexpected symlink {rel}: {target}")
            entries.append({"path": rel, "type": "symlink", "target": target})
        elif path.is_dir():
            entries.append({"path": rel, "type": "directory", "mode": oct(path.stat().st_mode & 0o7777)})
        elif path.is_file():
            entries.append({"path": rel, "type": "file", "sha256": digest(path), "mode": oct(path.stat().st_mode & 0o7777)})
        else:
            raise RuntimeError(f"unexpected fixture entry {rel}")
    return {"schemaVersion": 1, "entries": entries}


def verify(root, lock):
    validate_binary(root / "bin/busybox", lock["sha256"])
    actual = manifest(root)
    if actual != json.loads((root / "manifest.json").read_text()):
        raise RuntimeError("rootfs content differs from manifest")
    expected_paths = {"bin", "proc", "dev", "tmp", "bin/busybox"} | {f"bin/{a}" for a in APPLETS}
    if {entry["path"] for entry in actual["entries"]} != expected_paths:
        raise RuntimeError("rootfs has missing or unexpected entries")
    binary = root / "bin/busybox"
    version = subprocess.run([binary], capture_output=True, text=True, timeout=5)
    if f"BusyBox v{lock['version']} " not in version.stdout + version.stderr:
        raise RuntimeError("BusyBox version differs from lock")
    applets = subprocess.check_output([binary, "--list"], text=True, timeout=5).splitlines()
    if not set(APPLETS).issubset(applets):
        raise RuntimeError("BusyBox missing required applets")
    out = subprocess.check_output([binary, "sh", "-c", "echo m0-rootfs"], env={"PATH": "/bin"}, timeout=5)
    if out != b"m0-rootfs\n":
        raise RuntimeError("BusyBox execution failed")
    print("rootfs verified: static amd64 BusyBox, checksum, manifest, applets, basic execution")


def build(binary, destination, lock):
    validate_binary(binary, lock["sha256"])
    destination.parent.mkdir(exist_ok=True)
    previous = destination.with_name(destination.name + ".previous")
    if previous.exists():
        raise RuntimeError(f"previous fixture needs manual review: {previous}")
    with tempfile.TemporaryDirectory(prefix=".rootfs-", dir=destination.parent) as temp:
        staging = Path(temp) / "rootfs"
        staging.mkdir(mode=0o755)
        staging.chmod(0o755)
        for name in ("bin", "proc", "dev", "tmp"):
            (staging / name).mkdir(mode=0o755)
            (staging / name).chmod(0o755)
        (staging / "tmp").chmod(0o1777)
        shutil.copyfile(binary, staging / "bin/busybox")
        (staging / "bin/busybox").chmod(0o755)
        for name in APPLETS:
            (staging / "bin" / name).symlink_to("busybox")
        (staging / "manifest.json").write_text(json.dumps(manifest(staging), sort_keys=True, indent=2) + "\n")
        verify(staging, lock)
        if destination.exists():
            # Refuse to replace arbitrary user data or symlink destinations.
            if destination.is_symlink():
                raise RuntimeError("rootfs destination is a symlink")
            verify(destination, lock)
            destination.rename(previous)
        try:
            staging.rename(destination)
        except BaseException:
            if previous.exists():
                previous.rename(destination)
            raise
        if previous.exists():
            shutil.rmtree(previous)
    print(f"rootfs published: {destination}")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--verify", action="store_true")
    parser.add_argument("--busybox", type=Path)
    parser.add_argument("--destination", type=Path, default=ROOT / "testdata/rootfs")
    args = parser.parse_args()
    if args.destination.resolve() != (ROOT / "testdata/rootfs").resolve():
        raise RuntimeError("CLI destination is restricted to project testdata/rootfs")
    lock = json.loads((ROOT / "toolchain.lock.json").read_text())["busybox"]
    if args.verify:
        verify(args.destination, lock)
    else:
        build(args.busybox or ROOT / ".cache" / lock["sha256"], args.destination, lock)


if __name__ == "__main__":
    main()
