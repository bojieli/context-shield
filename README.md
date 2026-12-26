# Context Sieve

Screen tool results and subagent reports in stock Codex CLI and Claude Code. Keep the agent running with a fixed notice when a result fails review. No change to model endpoints or login. Go 1.23+, macOS/Linux, standard library only.

[中文快速指南](README.zh-CN.md) · [MIT](LICENSE)

**Scope** — successful synchronous hook delivery on supported paths. Native asynchronous messages can bypass hooks. For a separate task whose stdout must be held until review, use `delegate`. Read the coverage table before installing.

## Try it locally

From the checkout, build once and run a fixture-only service in terminal A.

```sh
go build -trimpath -o context-sieve .
./context-sieve serve --demo
```

In terminal B, simulate a result without touching either CLI configuration.

```sh
./context-sieve status
printf '%s\n' '{"hook_event_name":"PostToolUse","tool_name":"Bash","tool_response":{"stdout":"SIEVE_TEST_BLOCK"}}' | ./context-sieve hook claude
```

Expect a replacement with `[Content filtered]`. A passing result emits nothing. Demo mode allows everything except that literal marker. Stop it with Ctrl+C before enabling real hooks.

## Enable Jev

**Privacy** — the service sends covered raw results, potentially including source code, secrets, paths and subagent text, to [TypeSafe](https://help.typesafe.ai/articles/5974925716). Review data permissions and retention first. Keep the key in the service terminal only. Other processes with the same OS user can use the socket. Do not run the agent with the key exported.

In a dedicated service terminal with `TYPESAFE_API_KEY` provided by your secret manager, run

```sh
./context-sieve serve --parallel 16 --policy policy.json
```

In another terminal from the same checkout, select either or both clients.

```sh
./context-sieve status    # expect ready demo=false
./context-sieve install codex
./context-sieve install claude
```

Restart both CLIs. Review and trust the exact hooks in Codex via `/hooks`. Check Claude's `/hooks` as well. Never use the test runner's trust override in a real workspace. The installer stores the absolute executable path. Keep the binary in place. Reinstall and review after moving it.

The installer merges strict JSON in `$CODEX_HOME/hooks.json` and `$CLAUDE_CONFIG_DIR/settings.json` (defaults under ~/.codex and ~/.claude). It creates a private .sieve-backup-* alongside any existing file before changes. Avoid concurrent config edits. Backups may contain secrets. Inspect other hooks that modify the same response.

```sh
./context-sieve uninstall claude
./context-sieve uninstall codex
```

Restart the clients before stopping the service. Uninstall removes marked hook groups only. Backups remain local.

## What reaches the main model

| Route | Behavior on a flag or service failure |
|---|---|
| Codex local PostToolUse, including Bash and model-initiated MCP | Replace via block + reason. No turn termination requested. |
| Claude Bash, Read, Grep | Tool-specific replacement object. |
| Claude Glob | Empty file list. Treat it as inconclusive. |
| Claude MCP | Replacement text. Verify your server's output contract. |
| Claude foreground Agent/Task | Rewrite completed content. An async launch receipt carries no final report. |
| Claude SubagentHandback | Experimental PreToolUse updatedInput.message. Verify for your mode and version. |
| Both SubagentStop | Request one fixed reply. If stop_hook_active is true, allow termination to prevent an infinite loop. A noncompliant retry can reach the parent. |
| Explicit delegate command | Buffer child stdout. Print only a passing result or a fixed notice. Discard stderr. |

Other tools, hosted results, partial streams, direct agent messages, background notifications, history replay and unhooked failures can bypass review. A killed, disabled, untrusted or invalid hook, competing rewrites or schema drift can expose originals. Hooks do not undo actions, prevent provider refusals, or sanitize transcripts and telemetry. This text classifier does not interpret image bytes. Do not rely on it as the sole security boundary.

### Optional separate child

```sh
printf '%s\n' 'Explain why a test might be flaky.' | ./context-sieve delegate claude
printf '%s\n' 'Summarize this repository.' | ./context-sieve delegate codex
```

Use this command from the parent's shell tool in place of native delegation for selected tasks. It starts a separate billed CLI invocation with the current working directory and CLI credentials. Claude runs in print mode with built-in tools disabled. Codex runs ephemeral with a read-only sandbox in a trusted repository. Existing plugins and CLI settings still apply. No filtering of the prompt, child history or side effects. Timeout is five minutes. The outer shell hook may review the result again. The wrapper cannot force the parent to choose this route.

## Decisions and latency

One local socket request per covered result. The daemon reuses HTTP connections and sends one [Jev System One request](https://docs.typesafe.ai/introduction/quickstart) with all [Noul questions](https://docs.typesafe.ai/primitives/noul). Only pass when every risk probability is below allow_below. The bundled rules and 0.2 cutoff are examples. Calibrate with representative multilingual data. They cannot reproduce any provider's internal judgments.

- Max 16 concurrent outgoing calls by default. In-flight duplicates share a decision. Up to 4096 SHA-256 keys with five-minute expiry, scoped to the running service. No persistent result cache. Restart to reload policy.
- Over 32,000 serialized bytes yields a fixed notice without sending a prefix. HTTP timeout 3.5 s, queue plus judge 4 s, socket client 5 s, configured hook 10 s. No automatic retries. Outages are not cached. Status checks local liveness only.
- Socket defaults to ~/.context-sieve/guard.sock. For tests set SIEVE_SOCKET on both sides to a short path inside a private directory (0700). Use a separate directory per trust boundary.
- No guarantee on added latency. Host scheduling, queueing, tail latency and stop retries all matter.

## Verify

```sh
go vet ./...
go test -race ./...
go build .
python3 scripts/stock.py
```

The optional integration runner needs both CLIs on PATH and Python 3.10+. It creates temporary homes, uses loopback model fixtures, synthetic tool results and demo moderation. It inspects subsequent parent requests and checks a second tool call. It runs vetted test hooks with a process-local Codex trust override. Use only in a clean test environment. Run one scenario with `python3 scripts/stock.py codex/Agent`. The child fixture cooperates on retry. These tests establish host behavior, not live Jev accuracy, billing or latency.

Tested on macOS with Codex CLI 0.180.0 and Claude Code 2.1.358. Re-run after upgrades. For changes to adapters, include a synthetic regression test without private payloads.

References · [Codex hooks](https://learn.chatgpt.com/docs/hooks) · [Claude Code hooks](https://code.claude.com/docs/en/hooks) · [TypeSafe guardrails](https://docs.typesafe.ai/cookbooks/llm_guardrails)
