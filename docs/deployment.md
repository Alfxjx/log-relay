# LogRelay 部署与使用

## 本地构建

构建 Relay 需安装 Go 1.26 和 Node.js 20（20.9 及以上）。Go 依赖由 `go.mod` 和 `go.sum` 锁定，Angular 17 依赖由 `frontend/package-lock.json` 锁定。`make test` 和 `make build-linux` 会先构建控制台，将资源嵌入 Relay 二进制。

```bash
make test
make build-linux
make build-windows
```

产物位于 `dist/`。部署前核对目标系统版本和 amd64 架构。没有 Make 时，参照 [README](../README.md#build-and-run-locally) 构建前端，再用 `go build` 构建所需命令，比如 `go build -o dist/logrelay-fetch ./cmd/fetch`。

## Docker

```bash
docker compose up -d --build
```

在宿主机打开 `http://localhost:8080`，创建首个账户。该账户会成为管理员，数据保存在 `./relay-data`。默认端口只绑定宿主机的 `127.0.0.1`。

对外提供服务时，在宿主机用 Caddy 等反向代理为 `https://relay.example.com` 提供 HTTPS，代理上游设为 `127.0.0.1:8080`。在 `docker-compose.yml` 中将 `LOGRELAY_PUBLIC_URL` 改为对外的 HTTPS 地址。如果只供已有用户使用，在完成首次注册后将 `LOGRELAY_ALLOW_REGISTRATION` 改为 `"false"`。运行 `docker compose up -d` 应用配置，再到控制台生成 Agent 安装命令。通过 HTTPS 的 `/healthz` 检查服务。

## Linux systemd

创建独立低权限用户，将 Linux Relay 放到 `/usr/local/bin/logrelay-relay`，配置写到 `/etc/logrelay/relay.yaml`，数据目录为 `/var/lib/logrelay`。参考 `configs/relay.example.yaml`，将 `data_dir` 改为 `/var/lib/logrelay`。控制台可创建和撤销客户端与 Agent token。

```bash
sudo useradd -r -s /usr/sbin/nologin logrelay
sudo mkdir -p /var/lib/logrelay /etc/logrelay
sudo chown -R logrelay:logrelay /var/lib/logrelay
sudo cp dist/logrelay-relay /usr/local/bin/logrelay-relay
sudo cp configs/relay.example.yaml /etc/logrelay/relay.yaml
sudo cp scripts/logrelay-relay.service /etc/systemd/system/
```

编辑 `/etc/logrelay/relay.yaml` 后启动服务。

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now logrelay-relay
```

先在本机注册管理员，再按需将 `allow_registration` 改为 `false` 并重启 Relay。远程访问时，将 `public_url` 设为实际 HTTPS 地址，并用 `scripts/Caddyfile` 配置宿主机上的反向代理。

## Windows Agent

将 `logrelay-agent.exe` 和 `install-agent.ps1` 放在同一目录。用管理员 PowerShell 运行安装脚本，将占位符替换为控制台生成的 Agent token，并指定现有日志目录。

```powershell
.\install-agent.ps1 -Server "https://relay.example.com" -AgentToken "REPLACE_WITH_AGENT_TOKEN" -AllowPath "D:\example\Log"
Get-Content C:\logrelay\logs\agent.log -Tail 50
```

脚本默认把程序和 `agent.yaml` 安装到 `C:\logrelay`。用 `allow_paths` 指定允许采集的目录。仅采集日志时，省略 `deploy_targets`。采集所需权限为读取白名单目录，以及读写 `work_dir` 和 `log.dir`。

在测试环境排查配置时，可以停止已安装的 Agent 服务，再使用 `C:\logrelay\logrelay-agent.exe -c C:\logrelay\agent.yaml -foreground` 前台运行。配置或文件权限错误见启动终端、Agent 日志或 Windows 事件查看器。

## Windows 应用部署

在 Agent 的 `agent.yaml` 中显式配置目标后重启 Agent。下面的例子更新 `D:\example\app` 中的 Windows 服务，保留目标目录中的 `settings.json`。

```yaml
deploy_targets:
  example-app:
    dir: D:\example\app
    service_name: ExampleService
    preserve:
      - settings.json
```

部署桌面程序时，使用 `process_name: ExampleApp.exe` 和 `start_task: StartExampleApp` 代替 `service_name`。先在 Windows 任务计划程序中创建同名任务，以所需的桌面用户身份启动应用。为 Agent 账户授予目标目录读写权限，以及操作对应服务或进程和计划任务所需的权限。

将要覆盖的文件按安装目录中的相对路径放到 ZIP 根目录，然后运行：

```powershell
logrelay-push --server https://relay.example.com --agent AGENT_ID --target example-app --file .\release.zip --wait 10m
```

`AGENT_ID` 可用 Agent ID 或已配置的本地别名。CLI 默认从 `~/.logrelay/token` 读取客户端 token。Agent 会备份目标文件、应用更新并启动目标，部署失败时尝试回滚。

## 本地获取

将客户端 token 单独保存到 `~/.logrelay/token`。

```bash
logrelay-fetch --server https://relay.example.com --type ping --wait 30s
logrelay-fetch --server https://relay.example.com --type collect_logs \
  --param since=72h --param paths=Log --param include='*.log' \
  --param include='*.txt' --out ./remote-logs
```

`paths` 为白名单根目录名或其相对子目录。归档保留相对目录和 `logrelay-manifest.json`。Windows 多个根目录同名时，可分开选择子目录或文件，避免归档条目冲突。

退出码 0 表示成功，2 表示 Agent 报告任务失败，3 表示本地等待超时。`--no-extract` 只保存校验通过的 ZIP。下载 API 支持 HTTP Range，Fetch 校验通过后会原子改名。

## 保留与故障

Relay 默认清理七天前的结果文件和十四天前的终结任务记录。带文件的完成记录会随文件保留至清理。Agent 被中断时，Relay 回收过期租约并重新入队，最多三次领取。现场 Agent 日志与 Relay 访问日志可用于排障。

Kimi Code skill 位于 [`skills/logrelay/`](../skills/logrelay/)。安装到用户或项目 skill 目录后，可以用自然语言请求采集和查看应用日志。
