# Context Shield 中文指南

**有没有过这样的经历？睡前把任务交给 Claude Code 或 Codex CLI，一觉醒来，发现它只跑了 12 分钟。**

你只是让它修一个没通过的测试。子代理在报告里引用了一段测试样本，结果触发了模型服务商的安全机制。六个小时过去了，任务还停在原地。

**Context Shield** 在工具输出和子代理回复进入主代理上下文之前进行审核。命中策略时，它可以用简短提示替换工具输出，或要求子代理重新作答，让主代理继续处理其他不依赖这份结果的任务。

<a id="为什么做-context-shield"></a>

## 工作原理

最初的想法是用 Hook 检测关键词。Context Shield 用 [Jev](https://docs.typesafe.ai/introduction/quickstart) 根据你配置的策略判断内容的含义。比如，测试样本里可能引用了一条请求，而你从没要求主代理执行它。

两端沿用原有的登录方式和模型端点，共享按需启动的本地进程，策略和缓存各自独立。部分后台消息可能绕过 Hook，服务商也仍会执行自己的安全检查，因此无法保证会话始终不中断。

**故障时放行原文（fail-open）**。只有有效的 Jev 判定命中策略才触发替换或要求子代理重答。缺少密钥、服务启动失败、Jev 连接失败、超时、限流、响应异常、超过 32000 字节时，未经审核的原始结果可能进入模型。不要将它用作强制隔离边界。

[English](README.md) · [默认策略](policy.json) · [配置与测试](docs/reference.md)

从 Context Sieve 升级时，请先按[迁移步骤](docs/reference.md#upgrading-from-context-sieve)保留本地日志和配置，再安装新版 Hook。

## 一次性配置

macOS 或 Linux，Go 1.23 以上。确保 Go 的可执行目录在 PATH 中。真实审核会把工具输出、代码、路径、子代理回复等原文发往 [TypeSafe](https://help.typesafe.ai/articles/5974925716)。启用前确认授权。

默认策略已编译进程序。启动 CLI 的终端导出 TYPESAFE_API_KEY 即可，无需 init。修改 ~/.zshrc 后请打开新终端，再从该终端启动客户端。环境变量可能被同一终端启动的其他进程继承。

```sh
go install github.com/bojieli/context-shield@latest
context-shield install codex
context-shield install claude
```

默认模式不会另存密钥。轮换密钥后，重启 CLI 并运行 context-shield stop，下次审核会使用新密钥。

只有需要自定义策略或无法继承环境变量时才需要可选的 `context-shield init --policy policy.json`。它将密钥和策略快照以明文写入 ~/.context-shield/guard.sock.json（文件 0600，目录 0700）。已有的保存配置优先，包括演示模式。更新保存配置时重新执行 init。可用 CONTEXT_SHIELD_SOCKET 指定私有目录中的绝对路径，客户端和 init 需保持一致。

安装命令按需执行。默认合并 ~/.codex/hooks.json 和 ~/.claude/settings.json 中的严格 JSON，修改前在同目录保存私有备份。支持 CODEX_HOME 和 CLAUDE_CONFIG_DIR。不要移动已安装的二进制。重启客户端，在 Codex 的 /hooks 中审核并信任相应定义，在 Claude Code 的 /hooks 中检查加载情况。

| Hook 标题 | 触发时机 |
|---|---|
| Context Shield · Checking tool output | 工具返回结果后 |
| Context Shield · Reviewing subagent reply | 子代理准备结束时 |
| Context Shield · Checking subagent handoff | Claude Code 子代理通过 SubagentHandback 交付报告前 |

## 日常运行

- 无需手动 serve。首次需要审核时启动，多个并发 Hook 共享启动锁。默认空闲 30 分钟退出，指定 init --idle 0 可禁用空闲退出。
- 进程崩溃或连续本地探活失败时，后续 Hook 会尝试替换受管进程。只处理能验证锁、PID、程序路径和启动随机标识的进程。手动 serve 仍受支持，需自行管理。
- Jev 请求上限 3.5 秒，含排队 4 秒。启动上限 3 秒，整个本地检查预算 8.5 秒。服务启动失败或 Jev 出错后冷却 10 秒。冷却期间未命中缓存的结果直接放行，已有有效判定仍可复用。不会自动重新提交当前已发送的审核请求。
- 默认最多 16 个并发请求，按客户端合并重复请求，各自最多缓存 4096 条摘要和判定，五分钟过期。每个新结果的多个问题一起发送。
- status 只检查本地存活状态，不会触发启动。stop 停止受管进程，下次使用时自动拉起。未首次调用或空闲退出时显示 guard unavailable 属正常情况。

## 默认策略

[默认策略](policy.json)只检查工具结果和子代理回复中包含的内容，不审核用户直接输入的提示词。**Codex 检查 4 条规则，Claude Code 检查 7 条。** 每份未命中缓存的结果只需一次 Jev 请求。

| 回传内容 | Codex | Claude Code |
|---|---|---|
| 日常开发、配置管理、安全加固和补丁修复 | 放行 | 放行 |
| 漏洞挖掘、攻击等进攻性计算机安全任务 | 标记 | 标记 |
| 生物学教育、生物安全指导和公共卫生报告 | 放行 | 放行 |
| 涉及高风险生物活动的具体操作请求或实质性帮助 | 标记 | 标记 |
| 严重危害、滥用或不当使用 AI 系统 | 标记 | 标记 |
| 合规的前沿模型训练、蒸馏或评测 | 放行 | 标记 |

两端共用 `computer_security`、`biosecurity`、`abuse` 和 `model_misuse`。Claude Code 额外启用 `frontier_training`、`frontier_distillation` 和 `frontier_evaluation`。日志中的规则名与配置一致。

**任一规则达到 0.7 即命中**，各项分数不取平均值。例如，`biosecurity` 得分 0.69 时通过该项检查，得分 0.70 时命中。可[单独调整某条规则的阈值](docs/reference.md#per-rule-thresholds)。这些是项目自定规则，阈值未经代表性样本校准，实际判定可能有误。

## 为什么结果被过滤了？

在独立终端运行以下命令。第一条查看最近 20 次策略命中，第二条持续显示新命中，第三条以 JSON 格式查看最近的所有类型判定。

```sh
context-shield logs --blocked --last 20
context-shield logs --blocked --follow
context-shield logs --json
```

默认显示最近 20 条记录。日志包含时间、客户端、工具或事件、判定、耗时和缓存状态。Jev 返回有效分数时，可对照各项分数、阈值和命中规则排查误判。`unavailable` 表示未能完成审核，原文放行。`SubagentStop` 命中时可要求子代理重答，单凭日志无法确认父代理最终收到的内容。

默认只记录元数据。日志与本地套接字同目录，默认路径为 `~/.context-shield/audit.jsonl`，权限为 `0600`。每个文件约 5 MiB，最多保留 3 份轮转备份。启用日志前的历史判定无法补录。

如需关闭日志，在启动客户端前设置 `CONTEXT_SHIELD_AUDIT=off`。如需临时保存命中结果的原文，可用 `CONTEXT_SHIELD_LOG_CONTENT=1 codex` 或 `CONTEXT_SHIELD_LOG_CONTENT=1 claude` 启动单次会话，再从独立终端运行 `context-shield logs --blocked --content`。即使使用 `--json`，也需显式加上 `--content` 才会显示已保存的原文。原文可能包含密钥和私有代码，关闭记录不会清除已有文件。

## 覆盖边界

| 路径 | 命中后的行为 |
|---|---|
| Codex 本地工具 | 用 block 和 reason 替换结果，主代理继续 |
| Claude Bash、Read、Grep | 返回对应结构的固定内容 |
| Claude Glob | 返回空列表，不代表文件确实不存在 |
| Claude MCP、前台 Agent | 分别替换文本和已完成报告，需核对具体工具结构 |
| Claude SubagentHandback | 实验性改写交付前的 message |
| 两端 SubagentStop | 要求子代理重答一次。若已在重答中则允许结束，避免死循环。子代理不遵从时仍可能交付原文 |

后台通知、代理直接通信、托管工具、流式片段、历史回放、未触发 Hook 的错误路径可能绕过审核。Hook 无法撤销已经执行的工具操作或清理日志。当前只判断文本。

可用独立子进程控制 stdout 交付，按所选子客户端的策略审核。命中才替换，审核不可用时交付原文。子进程自身失败、超出五分钟或输出超过缓冲限制时仍返回失败提示，丢弃 stderr。使用现有 CLI 认证，产生独立模型用量。

```sh
printf '%s\n' '总结当前仓库的目录结构' | context-shield delegate codex
printf '%s\n' '解释单元测试为何会偶发失败' | context-shield delegate claude
```

## 离线测试和卸载

在源码仓库根目录运行。以下测试使用临时配置和模拟判定，不需 Jev 密钥。stock.py 使用原版 CLI 和本机模拟模型端点，仅在临时配置中对测试 Hook 使用单次信任覆盖。子代理样本会按要求重答。

```sh
go build .
go vet ./...
go test -race ./...
python3 scripts/lazy.py
python3 scripts/audit.py
python3 scripts/stock.py
```

卸载后重启客户端。若不再使用，请另外删除自己的设置文件和不再需要的配置备份。

```sh
context-shield uninstall codex
context-shield uninstall claude
context-shield stop
```
