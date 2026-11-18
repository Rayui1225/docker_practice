#!/usr/bin/env python3
"""Privileged M0 contract checks. No host-wide settings are changed."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import platform
import subprocess
import tempfile
import time

ROOT = Path(__file__).resolve().parents[2]
BIN = ROOT / "bin/gocontainer"
RESULTS = []


def command(args, expected=0, timeout=12):
    result = subprocess.run([str(a) for a in args], capture_output=True, text=True, timeout=timeout)
    if result.returncode != expected:
        raise AssertionError(f"command {args}: expected {expected}, got {result.returncode}\n{result.stdout}\n{result.stderr}")
    return result.stdout


def case(name, action):
    try:
        detail = action()
        RESULTS.append({"name": name, "status": "pass", "detail": detail})
        print(f"PASS {name}", flush=True)
    except Exception as error:
        RESULTS.append({"name": name, "status": "fail", "detail": str(error)})
        print(f"FAIL {name}: {error}", flush=True)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--cgroup-parent", type=Path, required=True)
    args = parser.parse_args()
    if os.geteuid() != 0:
        raise SystemExit("integration requires root")
    parent = args.cgroup_parent.resolve()
    if not (parent / "cgroup.max.depth").is_file():
        raise SystemExit("requires a provisioned non-root project cgroup subtree")
    output = ROOT / "artifacts" / time.strftime("m0-%Y%m%dT%H%M%SZ", time.gmtime())
    output.mkdir(parents=True, exist_ok=False)
    baseline_mounts = Path("/proc/self/mountinfo").read_text()
    baseline_hostname = Path("/proc/sys/kernel/hostname").read_text()
    baseline_children = sorted(p.name for p in parent.iterdir() if p.is_dir())

    def doctor(*extra, expected=0, prefix=()):
        out = command([*prefix, BIN, "doctor", "--scope", "core", "--cgroup-parent", parent, "--format", "json", *extra], expected)
        report = json.loads(out)
        if report["schemaVersion"] != 1 or report["passed"] != (expected == 0):
            raise AssertionError(report)
        return report

    def core():
        report = doctor()
        (output / "doctor.json").write_text(json.dumps(report, indent=2) + "\n")
        return report

    case("core doctor", core)
    case("bootstrap scope", lambda: json.loads(command([BIN, "doctor", "--scope", "bootstrap", "--format", "json"])))

    def nonroot():
        # Execute the binary through a world-traversable temporary directory;
        # source checkout can live under a private home directory.
        with tempfile.TemporaryDirectory(prefix="gocontainer-nonroot-") as work:
            folder = Path(work)
            folder.chmod(0o755)
            binary = folder / "gocontainer"
            binary.write_bytes(BIN.read_bytes())
            binary.chmod(0o755)
            out = command(["setpriv", "--reuid=65534", "--regid=65534", "--clear-groups", binary, "doctor", "--scope", "bootstrap", "--format", "json"], 125)
            report = json.loads(out)
            assert any(c["name"] == "root" and c["status"] == "fail" for c in report["checks"])
            return report

    case("non-root rejected", nonroot)

    def no_namespace_cap():
        report = doctor(prefix=("setpriv", "--bounding-set=-sys_admin"), expected=125)
        assert any(c["name"] == "namespaces" and c["status"] == "fail" for c in report["checks"])
        return report

    case("namespace permission failure", no_namespace_cap)

    def missing_controllers_real():
        import uuid
        leaf = parent / ("gocontainer-negative-" + uuid.uuid4().hex)
        leaf.mkdir()
        try:
            report = json.loads(command([BIN, "doctor", "--cgroup-parent", leaf, "--format", "json"], 125))
            assert any(c["name"] == "cgroup-parent" and "controller" in c["detail"] for c in report["checks"])
            return report
        finally:
            leaf.rmdir()

    case("controller not enabled (real cgroup)", missing_controllers_real)

    def readonly():
        with tempfile.TemporaryDirectory(prefix="gocontainer-readonly-") as work:
            # Only the short-lived unshare child sees this bind/remount.
            script = 'mount --make-rprivate /; mount --bind "$1" "$2"; mount -o remount,bind,ro "$2"; exec "$3" doctor --cgroup-parent "$2" --format json'
            out = command(["unshare", "--mount", "--", "bash", "-ec", script, "probe", parent, work, BIN], 125)
            report = json.loads(out)
            assert any(c["name"] == "cgroup-leaf" and c["status"] == "fail" for c in report["checks"])
            return report

    case("read-only subtree (private bind mount)", readonly)
    case("timeout rejected and probes reaped", lambda: doctor("--probe-timeout", "1ns", expected=125))

    def repeat():
        for _ in range(10):
            doctor()
        assert baseline_children == sorted(p.name for p in parent.iterdir() if p.is_dir())
        return "10 successful runs; no cgroup children left"

    case("10 repeated probes", repeat)

    def unchanged():
        assert baseline_mounts == Path("/proc/self/mountinfo").read_text(), "host mount table changed"
        assert baseline_hostname == Path("/proc/sys/kernel/hostname").read_text(), "host hostname changed"
        assert baseline_children == sorted(p.name for p in parent.iterdir() if p.is_dir()), "cgroup leftovers"
        # No re-exec probe may remain after any success/failure case.
        for process in Path("/proc").iterdir():
            if process.name.isdigit():
                try:
                    argv = (process / "cmdline").read_bytes().split(b"\0")
                except (FileNotFoundError, PermissionError, ProcessLookupError):
                    continue
                assert b"_doctor-probe" not in argv, f"probe child remains: {process.name}"
        return "host mounts/hostname unchanged; no project child or cgroup leftovers"

    case("cleanup and host invariants", unchanged)
    environment = {
        "schemaVersion": 1,
        "timeUTC": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        "kernel": platform.release(),
        "architecture": platform.machine(),
        "environment": "WSL2" if "microsoft" in platform.release().lower() else "Linux VM/host",
        "osRelease": Path("/etc/os-release").read_text(),
        "cgroupParent": str(parent),
        "controllers": (parent / "cgroup.controllers").read_text(),
        "subtreeControl": (parent / "cgroup.subtree_control").read_text(),
        "cgroupMembership": Path("/proc/self/cgroup").read_text(),
        "toolchain": json.loads((ROOT / "toolchain.lock.json").read_text()),
        "goVersion": command([ROOT / ".tools/go/bin/go", "version"]).strip(),
        "sourceFiles": {
            str(path.relative_to(ROOT)): hashlib.sha256(path.read_bytes()).hexdigest()
            for path in sorted([
                ROOT / "go.mod", ROOT / "toolchain.lock.json", ROOT / "Makefile",
                *ROOT.glob("cmd/**/*.go"), *ROOT.glob("internal/**/*.go"),
                *ROOT.glob("scripts/*.py"), *ROOT.glob("scripts/*.sh"),
                *ROOT.glob("tests/**/*.py"),
            ])
        },
        "results": RESULTS,
        "passed": all(item["status"] == "pass" for item in RESULTS),
    }
    (output / "report.json").write_text(json.dumps(environment, indent=2) + "\n")
    (output / "mountinfo.txt").write_text(baseline_mounts)
    # Privileged checks should leave their reports manageable by the invoking
    # developer, rather than requiring sudo to collect or remove evidence.
    uid = int(os.environ.get("SUDO_UID", os.getuid()))
    gid = int(os.environ.get("SUDO_GID", os.getgid()))
    for path in [*output.iterdir(), output]:
        os.chown(path, uid, gid)
    print(f"Evidence: {output}", flush=True)
    raise SystemExit(0 if environment["passed"] else 1)


if __name__ == "__main__":
    main()
