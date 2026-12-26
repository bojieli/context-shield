# Context Sieve 中文指南

适用于原版 Codex CLI 和 Claude Code。同步 Hook 把工具结果交给本机常驻服务，服务复用连接请求 Jev。通过审核时保留原结果，命中策略或服务不可用时返回固定提示，让主代理继续处理其他任务。无需更改模型端点、登录方式或客户端源码。

## 先做离线验证

macOS 或 Linux，Go 1.23 以上。以下命令只运行模拟服务。

```sh
go build -trimpath -o context-sieve .
./context-sieve serve --demo
```

另开一个终端进入项目目录，执行

```sh
./context-sieve status
printf '%s\n' '{"hook_event_name":"PostToolUse","tool_name":"Bash","tool_response":{"stdout":"SIEVE_TEST_BLOCK"}}' | ./context-sieve hook codex
printf '%s\n' '{"hook_event_name":"PostToolUse","tool_name":"Bash","tool_response":{"stdout":"SIEVE_TEST_BLOCK"}}' | ./context-sieve hook claude
```

预期两端都出现 `[Content filtered]`。将标记改成普通文本后，Hook 无输出，表示保留原结果。演示模式只匹配固定标记，不能用于真实审核。按 Ctrl+C 退出。

## 启用真实审核

**数据会离开本机。** Jev 会收到覆盖范围内的原始结果，可能包括源码、凭据和内部资料。先确认数据授权和 [TypeSafe 留存设置](https://help.typesafe.ai/articles/5974925716)。同一系统用户下的进程可以访问本地服务。

仅在服务终端用密钥管理器注入 `TYPESAFE_API_KEY`。保持服务运行。

```sh
./context-sieve serve --parallel 16 --policy policy.json
```

在另一个不含密钥的终端检查状态并按需安装。状态显示 `ready demo=false` 仅表示本地服务在线。可先用上面的 Hook 命令和无害数据验证真实服务。若出现 `Output unavailable`，检查密钥、网络、额度和返回格式。

```sh
./context-sieve status
./context-sieve install codex
./context-sieve install claude
```

安装会合并用户级 JSON，默认位置为 ~/.codex/hooks.json 和 ~/.claude/settings.json。支持 CODEX_HOME 与 CLAUDE_CONFIG_DIR。修改前在同目录保留私有备份。安装命令记录二进制绝对路径，移动后需重装。重启客户端，在 Codex 的 `/hooks` 中审核并信任相应定义，在 Claude Code 的 `/hooks` 中检查加载情况。

## 子代理和覆盖边界

| 路径 | 行为 |
|---|---|
| Codex 本地工具 | 用 block 和 reason 替换结果，主代理继续 |
| Claude Bash、Read、Grep | 返回对应结构的固定内容 |
| Claude Glob | 返回空列表，不代表文件确实不存在 |
| Claude MCP、前台 Agent | 分别替换文本和已完成报告，需核对具体工具结构 |
| Claude SubagentHandback | 实验性改写交付前的 message，未实测此模式 |
| 两端 SubagentStop | 要求子代理重答一次。若已在重答中则允许结束，避免死循环。子代理不遵从时仍可能交付原文 |

需要在程序层控制子进程输出时，可以让主代理通过 Bash 显式调用以下命令。它不会自动接管原生子代理。

```sh
printf '%s\n' '总结当前仓库的目录结构' | ./context-sieve delegate codex
printf '%s\n' '解释单元测试为何会偶发失败' | ./context-sieve delegate claude
```

该命令会使用你的 CLI 认证发起独立请求并产生用量。Codex 在受信任仓库使用只读沙箱，Claude 禁用内置工具。子进程的标准输出先完整缓存再审核，标准错误丢弃。进程失败、超过五分钟或输出超限时只返回固定提示。父代理的 Bash Hook 可能再次审核。子进程的输入、内部记录和副作用不受此输出过滤保护。

**无法承诺所有原文都被拦截。** 后台通知、代理直接通信、托管工具、流式片段、历史回放、客户端未触发的错误路径可能绕过 Hook。若 Hook 本身未获信任、被杀死、输出结构失配或被其他 Hook 覆盖，原文可能进入模型。审核无法撤回已执行的工具操作，也不清理本地日志。当前只做文本判断，不识别图片内容。

## 策略、性能和测试

- policy.json 提供示例策略，不能复现厂商内部判定。所有风险概率均低于 0.2 时才放行。请用自己的中英文样本校准。修改后重启服务。
- 每份新结果一次 Jev 请求，包含多个问题。默认最多 16 路并发。相同结果合并在途请求，内存最多缓存 4096 条摘要和判定，五分钟过期。故障不缓存。
- 序列化后超过 32000 字节整份替换。Jev 超时 3.5 秒，含排队 4 秒，本地客户端 5 秒，Hook 配置 10 秒。无自动重试。实际并行度和额外延迟取决于宿主及网络。
- 本机已验证 Codex 0.180.0 和 Claude Code 2.1.358。集成测试在临时配置中使用本机模拟模型和审核标记，检查主模型后续输入及第二次工具调用。子代理样本会按要求重答。测试使用单次信任覆盖，仅在干净测试环境运行。

```sh
go vet ./...
go test -race ./...
python3 scripts/stock.py
```

## 卸载

```sh
./context-sieve uninstall codex
./context-sieve uninstall claude
```

重启两个客户端后再停止服务，备份文件保留在原目录。更多协议细节见[英文文档](README.md)。
