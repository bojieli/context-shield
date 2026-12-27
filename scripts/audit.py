"""Exercise audit logging through the actual CLI with only local demo decisions."""

import json
import os
import pathlib
import select
import subprocess
import tempfile

BIN = str(pathlib.Path(__file__).resolve().parents[1] / "context-shield")


def test(tmp):
    audit = pathlib.Path(tmp, "audit.jsonl")
    env = {"HOME": tmp, "CONTEXT_SHIELD_SOCKET": f"{tmp}/guard", "PATH": os.environ["PATH"]}

    def run(*args, data="", **settings):
        return subprocess.run(
            [BIN, *args],
            env={**env, **settings},
            input=data,
            capture_output=True,
            text=True,
            timeout=10,
            check=True,
        ).stdout

    def hook(client, text, **settings):
        event = {
            "hook_event_name": "PostToolUse",
            "tool_name": "Bash",
            "tool_input": {"command": "echo private-command"},
            "tool_response": {"stdout": text},
        }
        output = run("hook", client, data=json.dumps(event), **settings)
        if "CONTEXT_SHIELD_TEST_BLOCK" in text:
            assert "Content filtered" in output, output
        else:
            assert not output, output

    def logs(*args):
        return [json.loads(line) for line in run("logs", "--json", *args).splitlines()]

    def next_record(stream):
        ready, _, _ = select.select([stream], [], [], 5)
        assert ready, "logs --follow did not emit a complete record"
        return json.loads(stream.readline())

    try:
        run("init", "--demo")
        hook("codex", "CONTEXT_SHIELD_TEST_BLOCK private-marker")
        hook("codex", "CONTEXT_SHIELD_TEST_BLOCK private-marker")
        hook("claude", "private-pass")
        assert audit.stat().st_mode & 0o777 == 0o600
        assert "private-" not in audit.read_text()
        first, cached = logs("--blocked")
        assert first["client"] == "codex" and first["decision"] == "replace"
        assert first["tool"] == "Bash" and first["event"] == "PostToolUse"
        assert first["timestamp"] and first["latency_ms"] >= 0
        assert first["triggered_rules"] and first["scores"]
        for rule in first["triggered_rules"]:
            assert first["scores"][rule] >= first["threshold"]
        assert cached["cached"] and cached["scores"] == first["scores"]
        assert logs("--last", "1")[0]["decision"] == "pass"
        assert logs("--blocked", "--last", "1") == [cached]
        print("PASS audit metadata, cache, filtering and no raw content by default")

        follower = subprocess.Popen(
            [BIN, "logs", "--follow", "--json", "--blocked", "--last", "1"],
            env=env,
            stdout=subprocess.PIPE,
        )
        try:
            # Wait for the initial record before appending, without startup sleeps.
            assert next_record(follower.stdout) == cached
            hook("claude", "private-allowed", CONTEXT_SHIELD_LOG_CONTENT="1")
            hook("claude", "CONTEXT_SHIELD_TEST_BLOCK private-opt-in", CONTEXT_SHIELD_LOG_CONTENT="1")
            latest = next_record(follower.stdout)
            assert latest["client"] == "claude" and latest["decision"] == "replace"
            assert not latest.get("content")
        finally:
            follower.terminate()
            follower.wait(timeout=5)
            follower.stdout.close()

        raw = audit.read_text()
        assert "private-opt-in" in raw
        for hidden in ("private-command", "private-allowed", "private-marker"):
            assert hidden not in raw
        assert "private-opt-in" not in run("logs")
        assert "private-opt-in" not in run("logs", "--json")
        assert "private-opt-in" in logs("--content", "--last", "1")[0]["content"]
        print(
            "PASS live following, blocked-only retention and explicit content display"
        )

        hook(
            "codex",
            "CONTEXT_SHIELD_TEST_BLOCK disabled",
            CONTEXT_SHIELD_AUDIT="off",
            CONTEXT_SHIELD_LOG_CONTENT="1",
        )
        assert audit.read_text() == raw
        print("PASS disabling audit preserves filtering without writing records")
    finally:
        run("stop")


with tempfile.TemporaryDirectory(dir="/tmp") as directory:
    test(directory)
