# LogRelay

[![License: AGPL-3.0](https://img.shields.io/badge/License-AGPL%20v3-blue.svg)](./LICENSE)

**LogRelay** is a self-hosted relay for collecting logs and diagnostic files on demand from remote machines.

Agents poll the relay over outbound connections. When you request a collection, the agent packages files from its configured directories and uploads a ZIP archive. The CLI verifies the archive before saving or extracting it locally.

## Features

- **Outbound agent connections** over HTTPS, with no inbound port or public IP required on agent machines.
- **Directory allowlists** for file collection and optional, explicitly configured deployment targets for Windows services and desktop applications.
- **Single-binary relay** with embedded SQLite and a web console.
- **Tenant isolation and revocable credentials** for agents and CLI clients.
- **Optional quotas** for agent limits, monthly transfer, retention and redemption codes.
- **Local file storage** behind a `BlobStore` interface.

## Architecture

```mermaid
flowchart LR
    Web["Web Console / logrelay-fetch CLI"] -->|HTTPS / Session or lr_cli_| Relay["logrelay-relay\n(SQLite + BlobStore + Web UI)"]
    Agent["logrelay-agent (Windows/Linux)\nOutbound Long-Poll (lr_agt_)"] -->|HTTPS| Relay
```

## Quick Start with Docker

```bash
docker compose up -d --build
```

Open `http://localhost:8080` and register your first account. The relay grants administrator privileges to the first account. The Compose port is published on the host's loopback interface. For agents on other machines, follow the [deployment guide](docs/deployment.md#docker) to configure HTTPS and decide whether public registration should stay enabled.

### Build and run locally

Install Go 1.26 and Node.js 20.9 or later in the 20.x series.

```bash
make frontend
go build -o logrelay-relay ./cmd/relay
./logrelay-relay
```

Without `make`, run `npm ci` and `npm run build` from `frontend/`, then run `go build` from the repository root as shown above. The relay listens on `127.0.0.1:8080` and stores data in `./relay-data` by default.

For frontend development, keep the relay on port `8080`, run `npm start` from `frontend/`, and open `http://localhost:4200`. The Angular dev server proxies `/api` to the relay.

## Connect an Agent

In the web console, go to **Agents → Add Agent** to generate an agent token and setup commands. Use your relay's HTTPS address for remote machines.

On Windows, open an elevated PowerShell window in the unpacked agent package. Replace the token placeholder and choose an existing log directory.

```powershell
.\install-agent.ps1 -Server "https://relay.example.com" -AgentToken "REPLACE_WITH_AGENT_TOKEN" -AllowPath "D:\app\logs"
```

For local testing against a relay on the same machine, you can pass `-AllowInsecure` with a loopback HTTP URL. On Linux or macOS, set the relay URL, token, `allow_paths`, `work_dir` and `log.dir` in `agent.yaml`, then build and run the agent:

```bash
go build -o logrelay-agent ./cmd/agent
./logrelay-agent -c agent.yaml -foreground
```

## Pull Logs

Create a **Client Token** in the web console and save it to `~/.logrelay/token`. Replace `AGENT_ID` with the agent's ID or a configured alias.

```bash
logrelay-fetch \
  --server https://relay.example.com \
  --agent AGENT_ID \
  --type collect_logs \
  --param since=24h \
  --param include='*.log' \
  --out ./remote-logs
```

See the [deployment guide](docs/deployment.md) for building the CLI and choosing collection paths.

## Deploy a Windows Update

Configure a named `deploy_targets` entry on the Windows agent before pushing a ZIP. Each target identifies the installation directory and either a Windows service or a desktop process with a scheduled task for restarting it. See the [deployment example](docs/deployment.md#windows-应用部署) for configuration and the `logrelay-push` command. For a collection-only agent, set `allow_paths` and omit `deploy_targets`.

## Enable Billing Quotas

By default, `billing.enabled` is `false`. To enable tenant quotas for agents, transfer and retention:

```yaml
# relay.yaml
listen: 127.0.0.1:8080
public_url: https://relay.example.com
billing:
  enabled: true
  max_downloads_per_file: 20
```

You can also set `LOGRELAY_BILLING_ENABLED=true`. Administrators can grant plan or transfer quotas and generate redemption codes in the **Admin** tab.

## License

LogRelay is licensed under the [GNU Affero General Public License v3.0](./LICENSE). If you modify the program and users interact with your version remotely over a network, AGPLv3 section 13 requires you to offer those users its corresponding source code.
