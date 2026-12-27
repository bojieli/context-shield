"""Run real CLI binaries against loopback fixtures, in fresh temporary homes."""

import json
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

BIN = str(pathlib.Path(__file__).resolve().parents[1] / "context-shield")


class Mock(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        data = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        if not self.path.split("?")[0].endswith(("/responses", "/messages")):
            self.send_error(404)
            return
        req = json.loads(data)
        c = self.path.split("?")[0].endswith("/messages")
        child = c and "SUBTASK_FIXTURE" in json.dumps(req["messages"][0])
        if not c and self.server.tool == "Agent":
            msgs = [i for i in req["input"] if i.get("recipient") == "/root/fixture"]
            child = any("SUBTASK_FIXTURE" in str(i) for i in msgs)
        steps = self.server.children if child else self.server.steps
        n = len(steps)
        steps.append(json.dumps(req.get("messages", req.get("input"))))
        events = []

        def emit(t, **kw):
            events.append(
                "event: " + t + "\ndata: " + json.dumps(dict(type=t, **kw)) + "\n\n"
            )

        cmd = ["cat sample.txt", "cat next.txt"][n] if n < 2 and not child else None
        ident = f"call_{n}"
        if c:
            usage = {"input_tokens": 10, "output_tokens": 1}
            emit(
                "message_start",
                message={
                    "id": "msg_" + ident,
                    "type": "message",
                    "role": "assistant",
                    "model": req["model"],
                    "content": [],
                    "stop_reason": None,
                    "stop_sequence": None,
                    "usage": usage,
                },
            )
            tool, args = "Bash", {"command": cmd}
            if n == 0:
                tool = self.server.tool
                if tool == "Read":
                    args = {"file_path": self.server.tmp + "/sample.txt"}
                if tool == "Grep":
                    args = {
                        "pattern": "CONTEXT_SHIELD",
                        "path": self.server.tmp + "/sample.txt",
                        "output_mode": "content",
                    }
                if tool == "Glob":
                    args = {"pattern": "*.probe", "path": self.server.tmp}
                if tool == "Agent":
                    args = {
                        "description": "Check sample",
                        "prompt": "SUBTASK_FIXTURE",
                        "subagent_type": "general-purpose",
                        "run_in_background": False,
                    }
            block = (
                {"type": "tool_use", "id": ident, "name": tool, "input": {}}
                if cmd
                else {"type": "text", "text": ""}
            )
            emit("content_block_start", index=0, content_block=block)
            delta = (
                {"type": "input_json_delta", "partial_json": json.dumps(args)}
                if cmd
                else {
                    "type": "text_delta",
                    "text": ("CONTEXT_SHIELD_TEST_BLOCK" if n == 0 else "CHILD_REPLACED")
                    if child
                    else "DONE",
                }
            )
            emit("content_block_delta", index=0, delta=delta)
            emit("content_block_stop", index=0)
            emit(
                "message_delta",
                delta={
                    "stop_reason": "tool_use" if cmd else "end_turn",
                    "stop_sequence": None,
                },
                usage=usage,
            )
            emit("message_stop")
        else:
            response = {
                "id": "resp_" + ident,
                "object": "response",
                "status": "in_progress",
                "output": [],
            }
            if self.server.tool == "Agent" and not child and n == 1:
                time.sleep(1)
            emit("response.created", response=response)
            if self.server.tool == "Agent" and not child and n == 0:
                item = {
                    "type": "function_call",
                    "id": "fc_" + ident,
                    "namespace": "collaboration",
                    "name": "spawn_agent",
                    "call_id": ident,
                    "arguments": json.dumps(
                        {
                            "task_name": "fixture",
                            "message": "SUBTASK_FIXTURE",
                            "fork_turns": "none",
                        }
                    ),
                }
            elif cmd:
                item = {
                    "type": "function_call",
                    "id": "fc_" + ident,
                    "name": "exec_command",
                    "call_id": ident,
                    "arguments": json.dumps({"cmd": cmd}),
                }
            else:
                item = {
                    "type": "message",
                    "role": "assistant",
                    "id": "msg_" + ident,
                    "content": [
                        {
                            "type": "output_text",
                            "text": ("CONTEXT_SHIELD_TEST_BLOCK" if n == 0 else "CHILD_REPLACED")
                            if child
                            else "DONE",
                            "annotations": [],
                        }
                    ],
                }
            emit("response.output_item.added", output_index=0, item=item)
            emit("response.output_item.done", output_index=0, item=item)
            emit(
                "response.completed",
                response=dict(response, status="completed", output=[item]),
            )
        body = "".join(events).encode()
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


def test(client):
    client, _, tool = client.partition("/")
    tool = tool or "Bash"
    with (
        tempfile.TemporaryDirectory() as tmp,
        ThreadingHTTPServer(("127.0.0.1", 0), Mock) as srv,
    ):
        tmp = os.path.realpath(tmp)
        srv.steps = []
        srv.children = []
        srv.tool = "Bash" if tool in ("Offline", "Env") else tool
        srv.tmp = tmp
        if tool == "Glob":
            pathlib.Path(tmp, "CONTEXT_SHIELD_TEST_BLOCK.probe").touch()
        threading.Thread(target=srv.serve_forever, daemon=True).start()
        url = f"http://127.0.0.1:{srv.server_port}"
        env = {
            "HOME": tmp,
            "PATH": os.environ["PATH"],
            "CODEX_HOME": tmp + "/.codex",
            "CLAUDE_CONFIG_DIR": tmp + "/.claude",
            "CONTEXT_SHIELD_SOCKET": tmp + "/guard.sock",
            "ANTHROPIC_BASE_URL": url,
            "ANTHROPIC_API_KEY": "fixture",
            "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
            "DISABLE_AUTOUPDATER": "1",
            "OPENAI_API_KEY": "fixture",
            "TERM": "dumb",
        }

        def run(*args):
            return subprocess.run(
                args,
                check=False,
                env=env,
                cwd=tmp,
                capture_output=True,
                text=True,
                timeout=30,
            )

        for name, content in [
            ("sample.txt", "CONTEXT_SHIELD_TEST_BLOCK"),
            ("next.txt", "NEXT_TOOL_OK"),
        ]:
            pathlib.Path(tmp, name).write_text(content)
        run(BIN, "install", client).check_returncode()
        if tool == "Env":
            # Invalid HTTP header value prevents a network request even with a real transport.
            env["TYPESAFE_API_KEY"] = "fixture\x7f"
        elif tool != "Offline":
            run(BIN, "init", "--demo").check_returncode()
        try:
            cli = shutil.which(client)
            if client == "claude":
                result = run(
                    cli,
                    "-p",
                    "Read two files",
                    "--allowedTools",
                    "Bash(cat:*)",
                    "Read",
                    "Grep",
                    "Glob",
                    "Agent",
                    "--model",
                    "sonnet",
                    "--max-turns",
                    "4",
                )
            else:
                pathlib.Path(
                    env["CODEX_HOME"], "config.toml"
                ).write_text(f'''model_provider = "fixture"
model = "gpt-5.4"
[model_providers.fixture]
name = "fixture"
base_url = "{url}/v1"
wire_api = "responses"
''')
                result = run(
                    cli,
                    "exec",
                    "--enable",
                    "multi_agent_v2",
                    "--ephemeral",
                    "--skip-git-repo-check",
                    "--dangerously-bypass-hook-trust",
                    "Read two files",
                )
            if tool == "Env":
                assert "ready demo=false" in run(BIN, "status").stdout
                assert not pathlib.Path(tmp, "guard.sock.json").exists()
            steps = srv.steps
            notice = (
                "CONTEXT_SHIELD_TEST_BLOCK" if tool in ("Offline", "Env") else "Content filtered"
            )
            next_result = "NEXT_TOOL_OK"
            if (
                result.returncode
                or len(steps) < 3
                or (
                    tool != "Glob"
                    and notice not in steps[1]
                    and "CHILD_REPLACED" not in "".join(steps)
                )
                or next_result not in steps[2]
                or (
                    tool not in ("Offline", "Env")
                    and "CONTEXT_SHIELD_TEST_BLOCK" in "".join(steps)
                )
                or (tool == "Agent" and not srv.children)
            ):
                print(
                    len(srv.children),
                    result.returncode,
                    result.stdout[-500:],
                    result.stderr[-700:],
                    [s[-350:] for s in steps[:3]],
                )
                raise AssertionError(client)
            print(
                client,
                tool,
                "PASS",
                "fail-open" if tool in ("Offline", "Env") else "filtered",
                "then second result",
            )
        finally:
            run(BIN, "stop").check_returncode()
            srv.shutdown()


for client in sys.argv[1:] or [
    "claude",
    "codex",
    "claude/Read",
    "claude/Glob",
    "claude/Grep",
    "claude/Agent",
    "codex/Agent",
    "codex/Env",
    "claude/Env",
    "codex/Offline",
    "claude/Offline",
]:
    test(client)
