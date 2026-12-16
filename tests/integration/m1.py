#!/usr/bin/env python3
"""M1 public CLI and privileged bootstrap tests, with reproducible evidence."""
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import platform
import shutil
import signal
import subprocess
import tempfile
import time

ROOT = Path(__file__).resolve().parents[2]
BIN = ROOT / "bin/gocontainer"


def main(milestone="M1"):
    if os.geteuid() != 0 or platform.machine() != "x86_64":
        raise SystemExit("M1 integration requires Linux amd64 root; no skip")
    output = ROOT / "artifacts" / datetime.now(timezone.utc).strftime(milestone.lower()+"-%Y%m%dT%H%M%S.%fZ")
    output.mkdir(parents=True)
    results = []
    rootfs_temp = tempfile.TemporaryDirectory(prefix="gocontainer-rootfs-tests-")
    rootfs_path = Path(rootfs_temp.name) / "root fs"
    shutil.copytree(ROOT / "testdata/rootfs", rootfs_path, symlinks=True)

    def case(name, args, expected=0, expected_stdout=None, env=None, timeout=15, with_rootfs=True):
        start = time.monotonic()
        record = {"name": name, "argv": [str(arg) for arg in args], "expectedExitCode": expected}
        if with_rootfs and "run" in record["argv"] and "--rootfs" not in record["argv"]:
            index = record["argv"].index("run") + 1
            record["argv"][index:index] = ["--rootfs", str(rootfs_path)]
        try:
            run = subprocess.run(record["argv"], capture_output=True, text=True, timeout=timeout, env=env)
            record.update(exitCode=run.returncode, stdout=run.stdout, stderr=run.stderr)
            if run.returncode != expected:
                raise AssertionError(f"expected {expected}, got {run.returncode}")
            if expected_stdout is not None and run.stdout != expected_stdout:
                raise AssertionError(f"unexpected stdout: {run.stdout!r}")
            record["passed"] = True
        except Exception as error:
            record.update(passed=False, error=str(error))
        record["seconds"] = round(time.monotonic() - start, 4)
        results.append(record)
        print(f"{'PASS' if record['passed'] else 'FAIL'} {name}", flush=True)
        if not record["passed"]:
            print(json.dumps(record, indent=2), flush=True)
        return record

    case(milestone+" bootstrap doctor", [BIN, "doctor", "--scope", "bootstrap", "--format", "json"])
    pattern = "^(TestOptions|TestProtocolRejectsMalformedFrames|TestM1)" if milestone == "M1" else "^Test"+milestone
    core = case(milestone+" privileged bootstrap matrix", [ROOT / ("bin/"+milestone.lower()+".test"), "-test.v", "-test.run="+pattern, "-test.timeout=120s"], timeout=140)
    (output / "bootstrap-tests.log").write_text(core.get("stdout", "") + core.get("stderr", ""))
    case("public echo", [BIN, "run", "--hostname", "m1-demo", "--", "/bin/echo", "hello"], expected_stdout="hello\n")
    case("public exit 7", [BIN, "run", "--", "/bin/sh", "-c", "exit 7"], expected=7, expected_stdout="")
    case("missing executable", [BIN, "run", "--", "/m1-does-not-exist"], expected=127, expected_stdout="")
    case("argv without host shell expansion", [BIN, "run", "--", "/bin/echo", "$(echo host-shell)", ";", "*"], expected_stdout="$(echo host-shell) ; *\n")
    case("payload env allowlist", [BIN, "run", "--", "/bin/busybox", "env"], expected_stdout="PATH=/usr/bin:/bin\n", env={"PATH": "/usr/bin:/bin", "M1_HOST_SENTINEL": "must-not-leak"})
    case("empty hostname rejected", [BIN, "run", "--hostname", "", "--", "/bin/echo"], expected=2)
    case("relative executable rejected", [BIN, "run", "--", "echo"], expected=2)
    case("missing separator rejected", [BIN, "run", "/bin/echo"], expected=2)
    case("internal entry rejected", [BIN, "_bootstrap"], expected=125)
    case("rootfs required", [BIN, "run", "--", "/bin/echo"], expected=2, with_rootfs=False)
    case("host root rejected", [BIN, "run", "--rootfs", "/", "--", "/bin/echo"], expected=2)
    with tempfile.TemporaryDirectory(prefix="gocontainer-m1-") as work:
        folder = Path(work)
        folder.chmod(0o755)
        nonexec = rootfs_path / "nonexec"
        nonexec.write_text("not executable")
        nonexec.chmod(0o600)
        case("non-executable payload", [BIN, "run", "--", "/nonexec"], expected=126, expected_stdout="")
        copy = folder / "gocontainer"
        shutil.copyfile(BIN, copy)
        copy.chmod(0o755)
        case("non-root run rejected", ["setpriv", "--reuid=65534", "--regid=65534", "--clear-groups", copy, "run", "--", "/bin/echo", "must-not-run"], expected=125, expected_stdout="")
    if milestone == "M3":
        for flag, value in [("--stop-timeout", "0s"), ("--log-limit", "0"), ("--log-limit", "67108865")]:
            case("invalid "+flag+"="+value, [BIN, "run", flag, value, "--", "/bin/echo"], expected=2)
        for sig, code in [(signal.SIGTERM, 23), (signal.SIGINT, 24)]:
            record = {"name": "public signal "+sig.name, "expectedExitCode": code}
            process = None
            try:
                for name in ["cli-ready", "cli-hup"]:
                    (rootfs_path / name).unlink(missing_ok=True)
                script = "trap 'exit 23' TERM; trap 'exit 24' INT; trap 'echo hup >/cli-hup' HUP; echo ready >/cli-ready; while :; do sleep 1; done"
                process = subprocess.Popen([BIN, "run", "--rootfs", rootfs_path, "--stop-timeout", "2s", "--", "/bin/sh", "-c", script], stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
                for marker in ["cli-ready", "cli-hup"]:
                    deadline = time.monotonic() + 5
                    while not (rootfs_path / marker).exists():
                        if time.monotonic() > deadline or process.poll() is not None:
                            raise AssertionError("signal handshake failed: "+marker)
                        time.sleep(0.005)
                    if marker == "cli-ready":
                        process.send_signal(signal.SIGHUP)
                process.send_signal(sig)
                stdout, stderr = process.communicate(timeout=5)
                record.update(exitCode=process.returncode, stdout=stdout, stderr=stderr)
                if process.returncode != code:
                    raise AssertionError(f"expected {code}, got {process.returncode}")
                record["passed"] = True
            except Exception as error:
                record.update(passed=False, error=str(error))
            finally:
                if process is not None and process.poll() is None:
                    process.kill()
                    process.communicate(timeout=5)
            results.append(record)
            print(f"{'PASS' if record['passed'] else 'FAIL'} {record['name']}", flush=True)
            if not record["passed"]:
                print(json.dumps(record, indent=2), flush=True)
    sources = sorted([
        ROOT / "go.mod", ROOT / "toolchain.lock.json", ROOT / "Makefile",
        *ROOT.glob("cmd/**/*.go"), *ROOT.glob("internal/**/*.go"),
        *ROOT.glob("scripts/*.py"), *ROOT.glob("scripts/*.sh"), *ROOT.glob("tests/**/*.py"),
    ])
    report = {
        "schemaVersion": 1,
        "milestone": milestone,
        "timeUTC": datetime.now(timezone.utc).isoformat(),
        "environment": "WSL2" if "microsoft" in platform.release().lower() else "Linux VM/host",
        "kernel": platform.release(), "architecture": platform.machine(),
        "osRelease": Path("/etc/os-release").read_text(),
        "goVersion": subprocess.check_output([ROOT / ".tools/go/bin/go", "version"], text=True).strip(),
        "toolchain": json.loads((ROOT / "toolchain.lock.json").read_text()),
        "sourceFiles": {str(path.relative_to(ROOT)): hashlib.sha256(path.read_bytes()).hexdigest() for path in sources},
        "results": results,
        "passed": all(record["passed"] for record in results),
    }
    (output / "report.json").write_text(json.dumps(report, indent=2) + "\n")
    uid, gid = int(os.environ.get("SUDO_UID", os.getuid())), int(os.environ.get("SUDO_GID", os.getgid()))
    for path in [*output.iterdir(), output]:
        os.chown(path, uid, gid)
    rootfs_temp.cleanup()
    print(f"Evidence: {output}", flush=True)
    raise SystemExit(0 if report["passed"] else 1)


if __name__ == "__main__":
    main()
