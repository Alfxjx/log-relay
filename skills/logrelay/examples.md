# 调用示例

## 1. 探活与拉取最近日志

用户：分析远程测试机最近 72 小时的应用日志。

先运行探活（支持 `--agent` 传 `~/.logrelay/agents.yaml` 里的别名、SaaS Agent 名称或 `agent_id`）：

```powershell
logrelay-fetch --server "https://relay.example.com" --agent "测试机1" --type ping --wait 30s
```

取日志：

```powershell
logrelay-fetch --server "https://relay.example.com" `
  --agent "测试机1" `
  --type collect_logs `
  --param since=72h `
  --param paths=Log `
  --out .\remote-logs `
  --wait 10m
```

成功后读取输出中的 `extracted →` 路径，在该目录下查看 `logrelay-manifest.json` 和应用日志。

## 2. 拉取测试机整目录所有文件

```powershell
logrelay-fetch --server "https://relay.example.com" `
  --agent "测试机1" `
  --type collect_logs `
  --param paths=Log `
  --param include=* `
  --param since=87600h `
  --out .\remote-dir `
  --wait 10m
```

## 3. 推送更新包并自动部署（Windows 服务或前台程序）

```powershell
logrelay-push --server "https://relay.example.com" `
  --agent "测试机1" `
  --target "example-app" `
  --file .\release.zip `
  --wait 10m
```

如果 CLI 未加入当前终端的 PATH，使用：

```powershell
& "$env:LOCALAPPDATA\LogRelay\logrelay-fetch.exe" --server "https://relay.example.com" --type ping --wait 30s
& "$env:LOCALAPPDATA\LogRelay\logrelay-push.exe" --server "https://relay.example.com" --agent "测试机1" --target "example-app" --file .\release.zip
```

将 `relay.example.com` 替换为自己的中继地址，例如 `~/.logrelay/server` 中保存的地址。将 token 保存在本机凭据文件中。
