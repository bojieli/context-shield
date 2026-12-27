# Configuration and coverage

[Quick start](../README.md) · [Default policy](../policy.json)

## Configuration

From a source checkout, an optional `./context-sieve init --policy policy.json` saves a custom policy snapshot and key for clients that lack the environment variable. This writes plaintext ~/.context-sieve/guard.sock.json (0600 in a 0700 directory). Existing saved settings take precedence, including demo mode. Re-run init to update saved settings. In environment mode, restart the CLI with the new key and run `./context-sieve stop` to replace a running worker after rotation.

The first covered result starts a detached worker. Concurrent hooks share a launch lock. The managed worker exits after 30 idle minutes (init --idle 0 disables expiry). On repeated local health failures a hook can replace the worker after checking its kernel lock owner, binary path and startup nonce. Manual serve processes are never killed. Use status for a passive health check and stop to retire the managed worker until the next check. Local health is independent of Jev availability.

The installer merges strict JSON in `$CODEX_HOME/hooks.json` and `$CLAUDE_CONFIG_DIR/settings.json` (defaults under ~/.codex and ~/.claude). It creates a private .sieve-backup-* alongside any existing file before changes. Avoid concurrent config edits. Backups may contain secrets. Inspect other hooks that modify the same response.

## What reaches the main model

| Route | Behavior on a policy flag |
|---|---|
| Codex local PostToolUse, including Bash and model-initiated MCP | Replace via block + reason. No turn termination requested. |
| Claude Bash, Read, Grep | Tool-specific replacement object. |
| Claude Glob | Empty file list. Treat it as inconclusive. |
| Claude MCP | Replacement text. Verify your server's output contract. |
| Claude foreground Agent/Task | Rewrite completed content. An async launch receipt carries no final report. |
| Claude SubagentHandback | Experimental PreToolUse updatedInput.message. Verify for your mode and version. |
| Both SubagentStop | Request one fixed reply. If stop_hook_active is true, allow termination to prevent an infinite loop. A noncompliant retry can reach the parent. |
| Explicit delegate command | Buffer child stdout. Print the result unless flagged or the child itself fails. Discard stderr. |

Other tools, hosted results, partial streams, direct agent messages, background notifications, history replay and unhooked failures can bypass review. A killed, disabled, untrusted or invalid hook, competing rewrites or schema drift can expose originals. Hooks do not undo actions, prevent provider refusals, or sanitize transcripts and telemetry. This text classifier does not interpret image bytes. Do not rely on it as the sole security boundary.

### Optional separate child

```sh
printf '%s\n' 'Explain why a test might be flaky.' | ./context-sieve delegate claude
printf '%s\n' 'Summarize this repository.' | ./context-sieve delegate codex
```

Use this command from the parent's shell tool in place of native delegation for selected tasks. It starts a separate billed CLI invocation with the current working directory and CLI credentials. Claude runs in print mode with built-in tools disabled. Codex runs ephemeral with a read-only sandbox in a trusted repository. Existing plugins and CLI settings still apply. No filtering of the prompt, child history or side effects. Timeout is five minutes. The outer shell hook may review the result again. The wrapper cannot force the parent to choose this route.

## Decisions and latency

Each covered result uses a local socket for health checks and review. The daemon reuses HTTP connections and sends one [Jev System One request](https://docs.typesafe.ai/introduction/quickstart) with all [Noul questions](https://docs.typesafe.ai/primitives/noul). Only pass when every risk probability is below allow_below. The bundled rules and 0.5 cutoff are examples. Calibrate with representative multilingual data. They cannot reproduce any provider's internal judgments.

Both profiles screen computer security tasks (including authorized work), serious harm and model abuse. Claude additionally flags frontier model training, distillation and evaluation including legitimate research. These local rules are intentionally broader than [OpenAI usage policies](https://openai.com/policies/usage-policies/), [Anthropic usage policy](https://www.anthropic.com/legal/aup) and [commercial terms](https://www.anthropic.com/legal/commercial-terms). Edit questions and client_questions in policy.json. Only returned content is screened, including requests embedded in results. Direct user prompts remain unchanged.

- Max 16 concurrent outgoing calls by default. In-flight duplicates share a decision. Up to 4096 SHA-256 keys with five-minute expiry, per client. No persistent result cache.
- Over 32,000 serialized bytes passes without review. HTTP timeout 3.5 s, queue plus judge 4 s, socket client 5 s, configured hook 10 s. Startup budget 3 s, total check budget 8.5 s. No automatic resubmission. A failed launch or judge error triggers a 10 s cooldown. Existing cached verdicts remain usable during a Jev outage. Status checks local liveness only.
- Socket defaults to ~/.context-sieve/guard.sock. For tests set SIEVE_SOCKET on both sides to a short path inside a private directory (0700). Use a separate directory per trust boundary.
- No guarantee on added latency. Host scheduling, queueing, tail latency and stop retries all matter.

## Verify

```sh
go vet ./...
go test -race ./...
go build .
python3 scripts/lazy.py
python3 scripts/stock.py
```

The optional integration runner needs both CLIs on PATH and Python 3.10+. It creates temporary homes, uses loopback model fixtures, synthetic tool results and demo moderation. It inspects subsequent parent requests and checks a second tool call. It runs vetted test hooks with a process-local Codex trust override. Use only in a clean test environment. Run one scenario with `python3 scripts/stock.py codex/Agent`. The child fixture cooperates on retry. These tests establish host behavior, not live Jev accuracy, billing or latency.

Tested on macOS with Codex CLI 0.180.0 and Claude Code 2.1.358. Re-run after upgrades. For changes to adapters, include a synthetic regression test without private payloads.

References · [Codex hooks](https://learn.chatgpt.com/docs/hooks) · [Claude Code hooks](https://code.claude.com/docs/en/hooks) · [TypeSafe guardrails](https://docs.typesafe.ai/cookbooks/llm_guardrails)
