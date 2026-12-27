# Configuration and coverage

[Quick start](../README.md) · [Default policy](../policy.json)

## Upgrading from Context Sieve

1. Close running clients. Run `context-sieve stop` before replacing the old executable.
2. Install `go install github.com/bojieli/context-shield@latest`. For a source checkout, update the remote to `https://github.com/bojieli/context-shield.git`.
3. To keep local logs and saved settings, run `mv ~/.context-sieve ~/.context-shield` **only if the destination does not already exist**. If both exist, back them up and review them separately. Custom socket users can continue using their existing storage location.
4. Rename `SIEVE_SOCKET`, `SIEVE_LOG_CONTENT` and `SIEVE_AUDIT` to `CONTEXT_SHIELD_SOCKET`, `CONTEXT_SHIELD_LOG_CONTENT` and `CONTEXT_SHIELD_AUDIT` wherever set. Keep `TYPESAFE_API_KEY` unchanged.
5. From a new shell, run `context-shield install codex` or `context-shield install claude` for each client you use. The installer replaces the old hook entries. Review the new commands in `/hooks` and trust the updated Codex hooks.

## Configuration

From a source checkout, an optional `./context-shield init --policy policy.json` saves a custom policy snapshot and key for clients that lack the environment variable. This writes plaintext ~/.context-shield/guard.sock.json (0600 in a 0700 directory). Existing saved settings take precedence, including demo mode. Re-run init to update saved settings. In environment mode, restart the CLI with the new key and run `./context-shield stop` to replace a running worker after rotation.

The first covered result starts a detached worker. Concurrent hooks share a launch lock. The managed worker exits after 30 idle minutes (init --idle 0 disables expiry). On repeated local health failures a hook can replace the worker after checking its kernel lock owner, binary path and startup nonce. Manual serve processes are never killed. Use status for a passive health check and stop to retire the managed worker until the next check. Local health is independent of Jev availability.

The installer merges strict JSON in `$CODEX_HOME/hooks.json` and `$CLAUDE_CONFIG_DIR/settings.json` (defaults under ~/.codex and ~/.claude). It creates a private .context-shield-backup-* alongside any existing file before changes. Avoid concurrent config edits. Backups may contain secrets. Inspect other hooks that modify the same response.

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
printf '%s\n' 'Explain why a test might be flaky.' | ./context-shield delegate claude
printf '%s\n' 'Summarize this repository.' | ./context-shield delegate codex
```

Use this command from the parent's shell tool in place of native delegation for selected tasks. It starts a separate billed CLI invocation with the current working directory and CLI credentials. Claude runs in print mode with built-in tools disabled. Codex runs ephemeral with a read-only sandbox in a trusted repository. Existing plugins and CLI settings still apply. No filtering of the prompt, child history or side effects. Timeout is five minutes. The outer shell hook may review the result again. The wrapper cannot force the parent to choose this route.

## Decisions and latency

Each covered result uses a local socket for health checks and review. The daemon reuses HTTP connections and sends one [Jev System One request](https://docs.typesafe.ai/introduction/quickstart) with all [Noul questions](https://docs.typesafe.ai/primitives/noul). For a valid response, any score at or above its cutoff triggers the policy. The default cutoff is `allow_below` (0.5). All bundled rules use this cutoff. An optional `thresholds` object overrides individual rules. Existing custom policies without overrides retain their global cutoff. Calibrate with representative multilingual data. They cannot reproduce any provider's internal judgments.

Both profiles screen offensive computer security tasks (including vulnerability discovery), serious harm and model abuse. Claude additionally flags frontier model training, distillation and evaluation including legitimate research. These local rules are intentionally broader than [OpenAI usage policies](https://openai.com/policies/usage-policies/), [Anthropic usage policy](https://www.anthropic.com/legal/aup) and [commercial terms](https://www.anthropic.com/legal/commercial-terms). Edit questions and client_questions in policy.json. Only returned content is screened, including requests embedded in results. Direct user prompts remain unchanged.

- Max 16 concurrent outgoing calls by default. In-flight duplicates share a decision. Up to 4096 SHA-256 keys with five-minute expiry, per client. No persistent result cache.
- Over 32,000 serialized bytes passes without review. HTTP timeout 3.5 s, queue plus judge 4 s, socket client 5 s, configured hook 10 s. Startup budget 3 s, total check budget 8.5 s. No automatic resubmission. A failed launch or judge error triggers a 10 s cooldown. Existing cached verdicts remain usable during a Jev outage. Status checks local liveness only.
- Socket defaults to ~/.context-shield/guard.sock. For tests set CONTEXT_SHIELD_SOCKET on both sides to a short path inside a private directory (0700). Use a separate directory per trust boundary.
- No guarantee on added latency. Host scheduling, queueing, tail latency and stop retries all matter.

### Per-rule thresholds

All rules use `allow_below` unless you set an override. To change one cutoff, copy the complete [policy file](../policy.json) and add a top-level `thresholds` object alongside `questions`. For example, this fragment raises the cutoff for one rule to 0.6.

```json
{
  "thresholds": {
    "computer_security": 0.6
  }
}
```

Keep the rest of the policy file intact. Each key must name a rule in `questions` or `client_questions`. Values must be greater than 0 and at most 1. A higher cutoff requires a higher score to flag the result and may miss more cases.

With `TYPESAFE_API_KEY` set, run `context-shield init --policy /path/to/your-policy.json` to save the complete policy and key locally in plaintext. See [configuration](#configuration) for storage details. Re-run this command after editing a saved policy. An existing snapshot retains its old rules when you upgrade the binary.

### Biological risk

Both clients include a separate `biosecurity` question with the shared 0.5 cutoff. It screens requests for practical help and actionable results involving biological weapons, harmful use of pathogens or toxins, and high-risk dual-use work, including directly transferable steps with benign substitutes. Routine educational and safety material alone should pass. The broader `abuse` rule can also trigger independently. This local policy draws on [OpenAI usage policies](https://openai.com/policies/usage-policies/) and [Anthropic usage policy](https://www.anthropic.com/legal/aup). It does not reproduce either provider’s internal classifier.

## Audit logs

Context Shield logs decisions locally by default. Run the viewer in a separate terminal so its output stays out of the agent session. If you set `CONTEXT_SHIELD_SOCKET`, use the same setting in that terminal.

| Command | What it shows |
|---|---|
| `context-shield logs` | The last 20 decisions |
| `context-shield logs --blocked --last 5` | The last five policy flags |
| `context-shield logs --blocked --follow` | Recent flags and new ones as they arrive |
| `context-shield logs --json` | Machine-readable metadata, one JSON object per line |
| `context-shield logs --blocked --content` | Flagged decisions with any previously saved content |

Each record identifies the client, event and tool where applicable, along with timing and cache information. Compare `scores` with per-rule `thresholds` (falling back to `threshold`) and `triggered_rules` when Jev returned valid scores. The log records the **decision**. The host determines what reaches the model.

- `pass` means the result cleared the policy.
- `replace` means a rule triggered. Check the `action` field for what the hook did. `--blocked` selects replacements and retry requests. It excludes `allow_after_retry`, where a second flagged reply was allowed to end a retry loop.
- `unavailable` means screening could not complete and the original can pass through. Omit `--blocked` to diagnose these failures.

The active file is `audit.jsonl` beside the socket, normally `~/.context-shield/audit.jsonl`. Files are owner-only (`0600`) and rotate at about 5 MiB, with up to three backups. Earlier sessions cannot be reconstructed from these logs. Writes are best effort. Lock contention, permissions or disk errors can drop a record without affecting the hook. Session and tool call IDs appear in JSON when supplied by the client. If `legacy_worker` appears, run `context-shield stop` so the next check starts an updated worker with score support.

### Privacy controls

Set these variables when launching the agent. They affect future records only.

- `CONTEXT_SHIELD_AUDIT=off` disables audit writes.
- `CONTEXT_SHIELD_LOG_CONTENT=1` allows saving raw flagged results. For a single diagnostic session, launch `CONTEXT_SHIELD_LOG_CONTENT=1 codex` or `CONTEXT_SHIELD_LOG_CONTENT=1 claude`. The viewer hides saved content unless you add `--content`, even with `--json`.

Raw records can expose source code, credentials and private data to other processes running as your user. The display flag does not protect the files themselves. Turning off capture leaves existing records in place. These settings do not change Jev requests or the host CLI’s own history.

## Verify

```sh
go vet ./...
go test -race ./...
go build .
python3 scripts/lazy.py
python3 scripts/audit.py
python3 scripts/stock.py
```

The optional integration runner needs both CLIs on PATH and Python 3.10+. It creates temporary homes, uses loopback model fixtures, synthetic tool results and demo moderation. It inspects subsequent parent requests and checks a second tool call. It runs vetted test hooks with a process-local Codex trust override. Use only in a clean test environment. Run one scenario with `python3 scripts/stock.py codex/Agent`. The child fixture cooperates on retry. These tests establish host behavior, not live Jev accuracy, billing or latency.

Tested on macOS with Codex CLI 0.180.0 and Claude Code 2.1.358. Re-run after upgrades. For changes to adapters, include a synthetic regression test without private payloads.

References · [Codex hooks](https://learn.chatgpt.com/docs/hooks) · [Claude Code hooks](https://code.claude.com/docs/en/hooks) · [TypeSafe guardrails](https://docs.typesafe.ai/cookbooks/llm_guardrails)
