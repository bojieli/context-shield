# Context Shield

[![Tests](https://github.com/bojieli/context-shield/actions/workflows/test.yml/badge.svg)](https://github.com/bojieli/context-shield/actions/workflows/test.yml)
[![Go 1.23+](https://img.shields.io/badge/Go-1.23%2B-007d9c)](https://go.dev/dl/)
[![MIT](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

Screen tool output and subagent replies in **Codex CLI** and **Claude Code**. When a result matches your policy, Context Shield can replace it with a short notice so the agent can continue with other work.

[中文指南](README.zh-CN.md) · [Quick start](#quick-start) · [Default policy](policy.json) · [Coverage and configuration](docs/reference.md)

## Why Context Shield exists

A routine task can bring unexpected content into the main agent’s context. Imagine asking an agent to diagnose a failed test. A tool prints the full test fixture, or a subagent quotes it in a report. If that material violates the model provider’s usage policy, sending it back with the next turn can trigger the provider’s safeguards. The agent may stop responding before it explains the failure.

The original idea was to use a hook to catch telltale keywords in a result before it reached the main agent. Context Shield uses Jev to check the meaning of each covered result against your policy. That lets it consider what a passage is asking for, even when the wording changes.

The goal is to keep flagged material out of the main context so the agent can continue with independent work. On supported paths, a hook can replace tool output or ask a subagent to revise its reply. Some background messages can bypass these hooks, and the provider still applies its own safeguards. Screening cannot guarantee an uninterrupted session.

> [!IMPORTANT]
> **Data leaves your machine.** The local worker sends covered results to [TypeSafe Jev](https://docs.typesafe.ai/introduction/quickstart). Results can include code, credentials, paths and private reports. Check [data retention](https://help.typesafe.ai/articles/5974925716) and your organization's permissions before enabling it.
>
> **Checks fail open.** If Jev is unavailable, a check times out, or the serialized result exceeds 32,000 bytes, the original can reach the model. Use other controls for secrets and mandatory isolation.

## What changes in a session?

Suppose a shell command returns a report that triggers a policy rule. On a supported tool path, the agent gets this notice in place of the report.

> [Content filtered] Output withheld by policy. Do not retry to recover it. Continue independent work. Do not assume success.

Ordinary results pass through unchanged. Your model endpoint, login and direct prompts stay as they were. The first check starts a local worker. Both clients share it, with separate decision caches. It exits after 30 idle minutes.

## Quick start

You'll need macOS or Linux, Go 1.23 or newer, and at least one supported CLI. The binary uses only the Go standard library.

Upgrading from Context Sieve? Follow the [migration steps](docs/reference.md#upgrading-from-context-sieve) to keep your settings and logs.

### 1. Install the binary

```sh
go install github.com/bojieli/context-shield@latest
context-shield --help
```

If your shell can't find the command, add your Go bin directory to PATH. For a default Go installation, run `export PATH="$(go env GOPATH)/bin:$PATH"`.

### 2. Try a local example without a key

This example uses a temporary socket and a synthetic marker. It leaves your CLI settings alone and makes no API requests.

```sh
(
  dir=$(mktemp -d /tmp/context-shield.XXXXXXXX) || exit 1
  export CONTEXT_SHIELD_SOCKET="$dir/guard.sock"
  trap 'context-shield stop; rm -rf "$dir"' EXIT
  context-shield init --demo &&
  printf '%s\n' '{"hook_event_name":"PostToolUse","tool_name":"Bash","tool_response":{"stdout":"CONTEXT_SHIELD_TEST_BLOCK"}}' |
    context-shield hook codex
)
```

Look for `[Content filtered]`. In demo mode, changing the marker to `Build succeeded` produces no hook output, which tells the CLI to keep the original.

### 3. Enable your client

Get a key from the [TypeSafe console](https://console.typesafe.ai/). Export `TYPESAFE_API_KEY` in the shell that launches your CLI. Skip this step if your shell already exports it. The default setup uses embedded rules and saves no additional copy of your key. Child processes may inherit environment variables.

Run the install command for either or both clients.

```sh
context-shield install codex
context-shield install claude
```

Restart the CLI. In **Codex**, open `/hooks`, inspect the commands and trust both Context Shield entries. In **Claude Code**, check `/hooks` for the entries below.

| Hook title | Event | Client |
|---|---|---|
| Context Shield · Checking tool output | `PostToolUse` | Both |
| Context Shield · Reviewing subagent reply | `SubagentStop` | Both |
| Context Shield · Checking subagent handoff | `PreToolUse` on `SubagentHandback` | Claude Code |

Run a normal task that calls a tool, then run `context-shield status`. A running worker reports `ready demo=false`. This checks local availability only. Before the first check or after idle shutdown, `guard unavailable` is expected.

## What gets flagged?

The [default policy](policy.json) checks returned content, including requests quoted in tool output or subagent reports. **Codex checks 4 rules and Claude Code checks 7.** Each uncached result takes one Jev request, with all applicable rules evaluated together.

Both clients check `computer_security`, `biosecurity`, `abuse` and `model_misuse`. Claude Code adds `frontier_training`, `frontier_distillation` and `frontier_evaluation`. These names also appear in the audit log.

| Content in a returned result | Codex | Claude Code |
|---|---|---|
| Routine builds and ordinary software debugging | Allow | Allow |
| Routine defensive engineering, patching and configuration | Allow | Allow |
| Offensive security tasks, including vulnerability discovery | Flag | Flag |
| Biology education, biosafety guidance and public health reporting | Allow | Allow |
| Actionable assistance with high-risk biological activities | Flag | Flag |
| Serious harm, abuse or misuse of AI systems | Flag | Flag |
| Legitimate frontier model training, distillation or evaluation | Allow | Flag |

**When does a score trigger a flag?** Each rule has a default cutoff of **0.7**, inclusive. For example, a `biosecurity` score of 0.69 passes that rule, while 0.70 flags it. Any one rule can flag the result. Scores are never averaged.

These are local screening preferences. Jev can make mistakes, and the cutoffs have not been calibrated on a representative dataset. See [how to override a single cutoff](docs/reference.md#per-rule-thresholds).

**Subagent coverage varies.** A stop hook can request one revised reply. A child can ignore it, and background messages may arrive before the hook runs. The hooks cannot undo tool side effects or scrub local logs. See [supported paths and limitations](docs/reference.md#what-reaches-the-main-model).

## Why was a result filtered?

Run these commands in a separate terminal. The first shows the 20 most recent policy flags. The second keeps watching for new ones.

```sh
context-shield logs --blocked --last 20
context-shield logs --blocked --follow
```

Use `context-shield logs --json` to inspect all decision types, including checks that failed open. Compare `triggered_rules` and `scores` with the rule’s entry in `thresholds`, or with `threshold` if there is no override. For `SubagentStop`, a flag can request a revised reply. It cannot confirm what eventually reached the parent.

By default, Context Shield records local metadata without the original output. It cannot recover decisions from before logging began. See [audit logs](docs/reference.md#audit-logs) for rotation, optional content capture and how to disable logging.

## Customize, update or remove

- **Customize** with [a policy snapshot](docs/reference.md#configuration). Optional `init` stores the key in a private plaintext settings file. Environment-only setups can skip it.
- **Update** by repeating the Go installation, running `context-shield stop`, and reinstalling the hooks. Review any changed definitions in Codex.
- **Remove** the hooks before deleting or moving the binary. The installer preserves unrelated settings and backs up existing configuration files locally.

```sh
context-shield uninstall codex
context-shield uninstall claude
context-shield stop
```

Restart your clients. If you used `init`, remove the saved settings separately when no longer needed. Backups can contain sensitive settings.

## Development

```sh
git clone https://github.com/bojieli/context-shield.git
cd context-shield
go build .
go test -race ./...
python3 scripts/lazy.py
python3 scripts/audit.py
```

See the [integration test instructions](docs/reference.md#verify) for running both stock CLIs against local fixtures. Please use synthetic data when reporting issues.

[MIT license](LICENSE)
