"""Offline lifecycle tests. Only signal workers matching the private fixture nonce."""

import concurrent.futures
import json
import os
import pathlib
import signal
import subprocess
import tempfile
import time

BIN = str(pathlib.Path(__file__).resolve().parents[1] / "context-shield")


def test(tmp):
    path = pathlib.Path(tmp) / "guard"
    env = {"HOME": tmp, "CONTEXT_SHIELD_SOCKET": str(path), "PATH": os.environ["PATH"]}

    def run(*args, data="", check=True):
        return subprocess.run(
            [BIN, *args],
            env=env,
            input=data,
            capture_output=True,
            text=True,
            check=check,
            timeout=10,
        )

    def pid():
        nonce = path.with_suffix(".owner").read_text()
        lines = subprocess.check_output(
            ["/bin/ps", "-axww", "-o", "pid=,command="], text=True
        ).splitlines()
        matches = [
            int(line.split()[0])
            for line in lines
            if line.strip().split(None, 1)[1:] == [BIN + " worker " + nonce]
        ]
        assert len(matches) == 1, matches
        return matches[0]

    def hook(client="codex", marker="CONTEXT_SHIELD_TEST_BLOCK"):
        event = {
            "hook_event_name": "PostToolUse",
            "tool_name": "Bash",
            "tool_response": {"stdout": marker},
        }
        return run("hook", client, data=json.dumps(event)).stdout

    def burst():
        with concurrent.futures.ThreadPoolExecutor(12) as pool:
            results = list(pool.map(hook, ["codex", "claude"] * 6))
        assert all("Content filtered" in r for r in results), results
        return pid()

    try:
        run("init", "--demo")
        assert run("status", check=False).returncode
        first = burst()
        assert not hook("codex", "CONTEXT_SHIELD_TEST_FRONTIER")
        assert "Content filtered" in hook("claude", "CONTEXT_SHIELD_TEST_FRONTIER")
        assert not hook("codex", "CONTEXT_SHIELD_TEST_FRONTIER")
        assert pid() == first
        print("PASS single lazy worker and independent client caches")
        os.kill(first, signal.SIGSTOP)
        second = burst()
        assert second != first
        os.kill(second, signal.SIGKILL)
        assert burst() != second
        print("PASS hung and crashed worker replacement")
        run("init", "--demo", "--idle", "800ms")
        assert hook()
        time.sleep(1.2)
        assert run("status", check=False).returncode
        assert hook()
        run("stop")
        print("PASS idle exit and lazy restart")
        path.unlink(missing_ok=True)
        path.write_text("occupied")
        assert not hook()
        assert path.with_suffix(".failed").exists()
        assert not hook()
        assert path.read_text() == "occupied"
        print("PASS startup failure and cooldown allow original")
    finally:
        run("stop")


with tempfile.TemporaryDirectory(dir="/tmp") as d:
    test(d)
