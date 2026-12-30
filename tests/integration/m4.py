#!/usr/bin/env python3
"""M4 black-box checks. Each operation uses a fresh CLI process."""
from concurrent.futures import ThreadPoolExecutor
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
import traceback
import uuid

ROOT = Path(__file__).resolve().parents[2]
BIN = ROOT / "bin/gocontainer"
PREFIX = "m4-" + uuid.uuid4().hex[:12]
RUN = Path("/run/gocontainer")
DATA = Path("/var/lib/gocontainer")
results = []
ids = set()


def cli(*args, code=0, stdin=None):
    proc = subprocess.run([BIN, *args], input=stdin, capture_output=True, timeout=12, text=True)
    if proc.returncode != code:
        raise AssertionError(f"{args}: expected {code}, got {proc.returncode}: {proc.stderr} {proc.stdout[:500]}")
    return proc


def state(cid):
    return json.loads(cli("state", cid).stdout)


def until(check, seconds=4):
    deadline = time.monotonic() + seconds
    while not check():
        if time.monotonic() > deadline:
            raise AssertionError("condition timed out")
        time.sleep(0.02)


def case(name):
    def test(fn):
        start = time.monotonic()
        try:
            fn()
            results.append(dict(name=name, passed=True, seconds=round(time.monotonic()-start, 3)))
            print("PASS", name, flush=True)
        except Exception:
            results.append(dict(name=name, passed=False, error=traceback.format_exc()))
            print("FAIL", name, results[-1]["error"], flush=True)
        finally:
            for cid in list(ids):
                if (RUN / cid).exists() or (DATA / cid).exists():
                    try:
                        cli("delete", cid, "--force")
                    except Exception:
                        results.append(dict(name="cleanup "+cid, passed=False, error=traceback.format_exc()))
                ids.discard(cid)
        return fn
    return test


def tests(work):
    def fixture(suffix, script="sleep 30"):
        cid = PREFIX + "-" + suffix
        ids.add(cid)
        fs = work / (suffix + " root")
        shutil.copytree(ROOT / "testdata/rootfs", fs, symlinks=True)
        cfg = work / (suffix + ".json")
        cfg.write_text(json.dumps(dict(schemaVersion=1, hostname="m4-demo", rootfs=str(fs),
            network={"mode": "none"}, process=dict(args=["/bin/sh", "-c", script],
            env=["PATH=/usr/bin:/bin", "EXAMPLE=original"], cwd="/bin"))))
        return cid, fs, cfg

    @case("create barrier, config snapshot, live logs and independent wait")
    def _():
        cid, fs, cfg = fixture("life", 'echo "$EXAMPLE:$PWD"; echo err >&2; echo started >/marker; while [ ! -f /done ]; do sleep 0.1; done; exit 7')
        cli("create", cid, "--config", cfg)
        s = state(cid)
        assert s["status"] == "created" and s["exitCode"] is None and not (fs/"marker").exists()
        assert json.loads((RUN/cid/"config.json").read_text())["process"]["env"][-1] == "EXAMPLE=original"
        assert Path("/proc", str(s["init"]["pid"])).exists()
        assert (RUN/cid/"control.sock").is_socket()
        assert any(x["id"] == cid and x["status"] == "created" for x in json.loads(cli("ps").stdout))
        cfg.write_text("{}")
        cli("start", cid)
        until(lambda: (fs/"marker").exists())
        assert state(cid)["status"] == "running"
        cli("delete", cid, code=125)
        until(lambda: "original:/bin" in cli("logs", cid).stdout)
        assert cli("logs", cid).stderr == "err\n"
        with subprocess.Popen([BIN, "wait", cid]) as waiter:
            (fs/"done").touch()
            assert waiter.wait(timeout=6) == 7
        s = state(cid)
        assert s["status"] == "stopped" and s["exitCode"] == 7 and s["signal"] is None
        assert s["createdAt"] <= s["startedAt"] <= s["finishedAt"]
        assert json.loads((DATA/cid/"state.json").read_text()) == s
        cli("start", cid, code=125)
        cli("wait", cid, code=7)
        cli("stop", cid)
        cli("stop", cid)
        # Simulate loss of the volatile runtime directory after shutdown.
        until(lambda: not Path("/proc",str(s["monitor"]["pid"])).exists())
        (RUN/cid/"state.json").unlink()
        (RUN/cid/"config.json").unlink()
        (RUN/cid).rmdir()
        cli("wait",cid,code=7)
        assert "original:/bin" in cli("logs",cid).stdout
        cli("delete", cid)
        cli("delete", cid, code=125)
        assert (fs/"marker").exists() and not (RUN/cid).exists() and not (DATA/cid).exists()

    @case("parallel create and start, delayed start, rootfs lock")
    def _():
        cid, fs, cfg = fixture("parallel", "echo once >> /count; sleep 30")
        raw = json.loads(cfg.read_text())
        raw["setupTimeoutNs"] = 500000000
        cfg.write_text(json.dumps(raw))
        def race(*args):
            with ThreadPoolExecutor(max_workers=6) as pool:
                codes = list(pool.map(lambda _: subprocess.run([BIN, *args], capture_output=True, timeout=10).returncode, range(6)))
            assert sorted(codes) == [0]+[125]*5, codes
        race("create", cid, "--config", cfg)
        other = cid+"-other"
        ids.add(other)
        cli("create", other, "--config", cfg, code=125)
        assert state(other)["lastError"]
        time.sleep(0.6)  # intentionally exceed setup deadline while created
        assert not (fs/"count").exists()
        race("start", cid)
        until(lambda: (fs/"count").exists())
        assert (fs/"count").read_text()=="once\n"
        cli("delete", cid, "--force")
        assert not (RUN/cid).exists()
        cli("create", cid, "--config", cfg)
        cli("delete", cid)
        assert (fs/"count").read_text()=="once\n"

    @case("kill signals, PID and boot identity mismatch fail closed")
    def _():
        cid, fs, cfg = fixture("signals", "trap 'echo signal >/signal' USR1; trap 'exit 23' TERM; echo ready >/ready; while :; do sleep 0.1; done")
        cli("create", cid, "--config", cfg)
        cli("start", cid)
        until(lambda: (fs/"ready").exists())
        path = RUN/cid/"state.json"
        original = path.read_text()
        try:
            for field in ["init", "monitor", "bootId", "generation"]:
                s = json.loads(original)
                if field in ("init", "monitor"):
                    s[field]["startTime"] += 1
                else:
                    s[field] = "wrong"
                path.write_text(json.dumps(s))
                cli("kill", cid, "KILL", code=125)
        finally:
            path.write_text(original)
        assert state(cid)["status"] == "running"
        cli("kill", cid, "--signal", "SIGUSR1")
        until(lambda: (fs/"signal").exists())
        cli("stop", cid, "--timeout", "2s")
        cli("wait", cid, code=23)
        assert state(cid)["signal"] is None

    @case("stop deadline kills uncooperative group, wait returns signal")
    def _():
        cid, fs, cfg = fixture("timeout", "trap '' TERM; echo ready >/ready; sleep 30")
        cli("create", cid, "--config", cfg)
        cli("start", cid)
        until(lambda: (fs/"ready").exists())
        pid = state(cid)["init"]["pid"]
        start = time.monotonic()
        cli("stop", cid, "--timeout", "200ms")
        assert 0.18 <= time.monotonic()-start < 4
        cli("wait", cid, code=137)
        assert state(cid)["signal"] == 9 and not Path("/proc", str(pid)).exists()

    @case("exec errors and fast exits are distinct")
    def _():
        for n, args, code in [(1, ["/missing"],127), (2, ["/bin"],126), (3, ["/bin/sh","-c","exit 127"],127)]:
            cid, fs, cfg = fixture("exec"+str(n))
            raw = json.loads(cfg.read_text())
            raw["process"]["args"] = args
            cfg.write_text(json.dumps(raw))
            cli("create", cid, "--config", cfg)
            cli("start", cid, code=code if n!=3 else 0)
            cli("wait", cid, code=code)
            s = state(cid)
            assert bool(s["lastError"]) == (n!=3) and bool(s["startedAt"]) == (n==3)

    @case("monitor SIGKILL reports unknown and releases rootfs")
    def _():
        cid, fs, cfg = fixture("lost")
        cli("create", cid, "--config", cfg)
        cli("start", cid)
        s = state(cid)
        os.kill(s["monitor"]["pid"], signal.SIGKILL)
        until(lambda: not Path("/proc",str(s["init"]["pid"])).exists())
        assert state(cid)["status"]=="unknown"
        assert "unknown" in cli("wait", cid, code=125).stderr
        cli("kill", cid, "TERM", code=125)
        cli("delete", cid)
        cli("create", cid, "--config", cfg)

    @case("init failure cannot fabricate a payload exit")
    def _():
        cid, fs, cfg = fixture("initlost")
        cli("create", cid, "--config", cfg)
        cli("start", cid)
        os.kill(state(cid)["init"]["pid"], signal.SIGKILL)
        cli("wait", cid, code=125)
        s = state(cid)
        assert s["exitCode"] is None and s["lastError"]

    @case("detached monitor survives foreground CLI death")
    def _():
        cid, fs, _ = fixture("detach")
        proc = subprocess.Popen([BIN, "run", cid, "--rootfs", fs, "--", "/bin/sh", "-c",
                                 "echo running >/ready; sleep 30"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            until(lambda: (fs/"ready").exists())
        finally:
            proc.kill()
            proc.wait(timeout=4)
        assert state(cid)["status"] == "running"
        cli("kill", cid, "KILL")
        cli("wait", cid, code=137)
        assert state(cid)["signal"] == 9

    @case("named run stdin, logs, --rm and bounded output")
    def _():
        cid, fs, _ = fixture("attached")
        r = cli("run", cid, "--rootfs", fs, "--", "/bin/cat", stdin="abc\n")
        assert r.stdout=="abc\n" and cli("logs",cid).stdout==r.stdout
        cli("delete",cid)
        cli("run",cid,"--rm","--rootfs",fs,"--","/bin/sh","-c","exit 7",code=7)
        assert not (DATA/cid).exists() and not (RUN/cid).exists()
        cli("run",cid,"--rm","--rootfs",fs/"missing","--","/bin/echo",code=125)
        assert not (DATA/cid).exists() and not (RUN/cid).exists()
        cli("run",cid,"--rm","--rootfs",fs,"--","/missing",code=127)
        assert not (DATA/cid).exists() and not (RUN/cid).exists()
        cli("run",cid,"--rootfs",fs,"--log-limit","32","--","/bin/sh","-c","/bin/busybox yes x | /bin/busybox head -c 2000000")
        assert cli("logs",cid).stdout=="x\n"*16+"\n[gocontainer: output truncated]\n"

    @case("strict config, ID validation and retryable delete")
    def _():
        cid, fs, cfg = fixture("bad")
        for bad in ("../x","a..b","a b","a/b","-id","x"*64):
            cli("create",bad,"--config",cfg,code=2)
        original=cfg.read_text()
        cfg.write_text(original[:-1]+', "resources":{"pidsMax":10}}')
        cli("create",cid,"--config",cfg,code=2)
        assert not (RUN/cid).exists()
        cfg.write_text(original)
        cli("create",cid,"--config",cfg)
        extra=DATA/cid/"unexpected"
        extra.touch()
        cli("delete",cid,code=125)
        assert extra.exists() and state(cid)["cleanupPending"]
        extra.unlink()
        cli("delete",cid)


if __name__=="__main__":
    if os.geteuid() or platform.machine()!="x86_64":
        raise SystemExit("M4 requires linux/amd64 root")
    with tempfile.TemporaryDirectory(prefix="gocontainer-m4-") as folder:
        tests(Path(folder))
    files = [ROOT/"go.mod", ROOT/"Makefile", ROOT/"toolchain.lock.json", ROOT/"examples/busybox.json", *ROOT.glob("cmd/**/*.go"),
             *ROOT.glob("internal/**/*.go"), *ROOT.glob("scripts/*.py"), *ROOT.glob("scripts/*.sh"), *ROOT.glob("tests/**/*.py")]
    now=datetime.now(timezone.utc)
    out=ROOT/"artifacts"/now.strftime("m4-%Y%m%dT%H%M%S.%fZ")
    out.mkdir(parents=True)
    report=dict(schemaVersion=1,milestone="M4",timeUTC=now.isoformat(),kernel=platform.release(),architecture=platform.machine(),
                sourceFiles={str(f.relative_to(ROOT)):hashlib.sha256(f.read_bytes()).hexdigest() for f in sorted(files)},
                results=results,passed=all(r["passed"] for r in results))
    (out/"report.json").write_text(json.dumps(report,indent=2)+"\n")
    print("Evidence:",out)
    raise SystemExit(0 if report["passed"] else 1)
