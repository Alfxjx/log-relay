---
name: logrelay
description: 通过 LogRelay 获取远程 Windows 测试机的日志、数据或整目录文件，或向测试机推送更新包自动部署 Windows 服务及前台桌面程序。用户说“分析远程日志”“拉远程数据”“取远程机器的文件”“拉测试机目录”“推包到测试机”“更新测试机服务/程序”时使用。
---

# LogRelay

## 运行前提

- 开发机已安装 `logrelay-fetch`（拉取日志/目录）与 `logrelay-push`（推送部署）。若终端 `PATH` 未刷新，可直接调用 `"$env:LOCALAPPDATA\LogRelay\logrelay-fetch.exe"` 与 `"$env:LOCALAPPDATA\LogRelay\logrelay-push.exe"`。
- 中继 HTTPS 地址默认读取 `~/.logrelay/server`，客户端 token 读取 `~/.logrelay/token`。不输出 token，不把它写进仓库、日志或回复。
- 多台测试机别名映射可配置在 `~/.logrelay/agents.yaml`：
  ```yaml
  default: 测试机1
  agents:
    测试机1: example-agent-01
    测试机2: example-agent-02
  ```
  `--agent` 支持直接传别名（如 `--agent 测试机1`）、SaaS 控制台 Agent 名称，或原始 `agent_id`。
- 远程 Agent 服务已安装；不确定时先探活。

## 操作

1. 识别用户要求的目标机器（优先查 `~/.logrelay/agents.yaml` 或传给 `--agent`）、时间、目录和文件类型。默认 `since=72h`、`.log` 与 `.txt`。
2. 中继地址未指定时，用 `~/.logrelay/server` 的内容填入 `--server`。用户明确提供地址时，优先使用用户提供的地址。优先使用当前工作目录下的 `./remote-logs` 保存结果。
3. 探活：
   ```bash
   logrelay-fetch --server <address> --type ping --wait 30s
   # 多台测试机时指定别名或 agent_id：
   logrelay-fetch --server <address> --agent <别名或agent_id> --type ping --wait 30s
   ```
4. 取数 / 拉目录：
   ```bash
   # 拉取最近 72h 日志（默认 *.log, *.txt）
   logrelay-fetch --server <address> --agent <别名或agent_id> --type collect_logs --param since=72h --out ./remote-logs --wait 10m

   # 增量同步到本地目录（跳过未变文件，追加写入持续增长的日志，推荐日常使用）
   logrelay-fetch --server <address> --agent <别名或agent_id> --type collect_logs --sync --param include=* --param since=72h --out ./remote-logs --wait 10m

   # 拉取白名单目录下所有文件（不限类型、放宽时间窗口）
   logrelay-fetch --server <address> --agent <别名或agent_id> --type collect_logs --param paths=<目录名> --param include=* --param since=87600h --out ./remote-dir --wait 10m
   ```
   - `--agent <别名或agent_id>`：会自动查 `~/.logrelay/agents.yaml`，未配置且未传时由最先轮询到的在线 Agent 领取。
   - `paths` 只使用 Agent `allow_paths` 根目录名或其相对子目录；`include` 只填写文件名模式，可重复传递。采集 `.jsonl` 时显式添加 `--param include=*.jsonl`，拉整目录全部文件用 `--param include=*`。仅保留 `.zip` 不解压可加 `--no-extract`。
5. 推包与自动部署（支持 Windows 服务与前台桌面程序）：
   ```bash
   logrelay-push --server <address> --agent <别名或agent_id> --target <agent.yaml中的deploy_targets名称> --file <release.zip> --wait 10m
   ```
   - 测试机 `agent.yaml` 中需预先配置 `deploy_targets.<name>`：
     - **Windows 服务**：配置 `dir` + `service_name`（Agent 自动停服务 → 备份 → 覆盖并保留 `preserve` → 启服务 → 失败回滚）。
     - **前台桌面程序**：配置 `dir` + `process_name` + `start_task`（Agent 自动 `taskkill` 结束进程 → 备份 → 覆盖并保留 `preserve` → 通过 `schtasks /Run` 在桌面会话拉起界面 → 失败回滚）。
6. 从 `logrelay-fetch` 输出中获取 `extracted →` 的路径，读取 `logrelay-manifest.json` 和日志。AI 根据文件中的时间、错误和关联记录分析。
7. 展示本地结果目录和文件跳过数，并提示归档的远程保留期。副本清理由用户决定。
8. 退出码为 2 时报告 Agent 的任务错误，为 3 时提示检查远程 Agent 在线情况。不要自动重发高频任务。

## 数据分析

根据应用文档解释报文归档和状态文件。采集应用状态或业务数据前，先确定所需范围和目标目录。只分析用户授权的本地副本。
