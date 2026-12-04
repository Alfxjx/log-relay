#!/usr/bin/env bash
set -euo pipefail

usage() {
    cat <<'USAGE'
Usage:
  sudo bash install-relay.sh --client-token <64-hex> --agent-token <64-hex>
  sudo bash install-relay.sh --client-token-file /path/to/token --agent-token-file /path/to/token

Installs Linux amd64 logrelay-relay on 127.0.0.1:8080 and creates a systemd service.
Configure the HTTPS reverse proxy and domain separately. Existing relay.yaml is preserved;
when it exists the script only replaces the binary and does not restart the service.
USAGE
}

CLIENT_TOKEN=""
AGENT_TOKEN=""
while (($#)); do
    case "$1" in
        --client-token)
            CLIENT_TOKEN="${2:-}"
            shift 2
            ;;
        --agent-token)
            AGENT_TOKEN="${2:-}"
            shift 2
            ;;
        --client-token-file)
            if [[ -z ${2:-} || ! -f $2 ]]; then
                printf 'Missing client token file.\n' >&2
                exit 2
            fi
            CLIENT_TOKEN="$(<"$2")"
            shift 2
            ;;
        --agent-token-file)
            if [[ -z ${2:-} || ! -f $2 ]]; then
                printf 'Missing agent token file.\n' >&2
                exit 2
            fi
            AGENT_TOKEN="$(<"$2")"
            shift 2
            ;;
        -h|--help)
            usage
            exit 0
            ;;
        *)
            printf 'Unknown argument: %s\n' "$1" >&2
            usage >&2
            exit 2
            ;;
    esac
done

if [[ $EUID -ne 0 ]]; then
    printf 'Run this installer as root, for example with sudo.\n' >&2
    exit 1
fi

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
for file in "$SCRIPT_DIR/bin/logrelay-relay" "$SCRIPT_DIR/logrelay-relay.service"; do
    if [[ ! -f "$file" ]]; then
        printf 'Missing package file: %s\n' "$file" >&2
        exit 1
    fi
done
if [[ ! -f /etc/os-release ]]; then
    printf 'This package requires a Linux server with systemd.\n' >&2
    exit 1
fi
if [[ "$(uname -m)" != "x86_64" ]]; then
    printf 'This binary supports Linux amd64 only; current architecture: %s\n' "$(uname -m)" >&2
    exit 1
fi
if ! command -v systemctl >/dev/null 2>&1; then
    printf 'systemctl is required.\n' >&2
    exit 1
fi

CONFIG=/etc/logrelay/relay.yaml
if [[ ! -f $CONFIG ]]; then
    if [[ ! $CLIENT_TOKEN =~ ^[0-9a-fA-F]{64}$ ]]; then
        printf 'Provide a valid --client-token or --client-token-file.\n' >&2
        exit 2
    fi
    if [[ ! $AGENT_TOKEN =~ ^[0-9a-fA-F]{64}$ ]]; then
        printf 'Provide a valid --agent-token or --agent-token-file.\n' >&2
        exit 2
    fi
    if [[ "${CLIENT_TOKEN,,}" == "${AGENT_TOKEN,,}" ]]; then
        printf 'Client and agent tokens must be different.\n' >&2
        exit 2
    fi
fi

if ! id logrelay >/dev/null 2>&1; then
    useradd --system --home-dir /var/lib/logrelay --shell /usr/sbin/nologin logrelay
fi
install -d -m 0750 -o logrelay -g logrelay /var/lib/logrelay
install -d -m 0750 -o root -g logrelay /etc/logrelay
install -m 0755 -o root -g root "$SCRIPT_DIR/bin/logrelay-relay" /usr/local/bin/logrelay-relay
install -m 0644 -o root -g root "$SCRIPT_DIR/logrelay-relay.service" /etc/systemd/system/logrelay-relay.service

CREATED_CONFIG=0
if [[ ! -f $CONFIG ]]; then
    umask 077
    cat > "$CONFIG" <<EOF
listen: 127.0.0.1:8080
data_dir: /var/lib/logrelay
max_upload_mb: 500
max_pending: 30m
lease: 10m
poll_wait_max: 60s
client_tokens:
  - "$CLIENT_TOKEN"
agent_tokens:
  - "$AGENT_TOKEN"
retention:
  files_days: 7
  tasks_days: 14
EOF
    chown root:logrelay "$CONFIG"
    chmod 0640 "$CONFIG"
    CREATED_CONFIG=1
fi

systemctl daemon-reload
if [[ $CREATED_CONFIG -eq 1 ]]; then
    systemctl enable --now logrelay-relay
    for attempt in 1 2 3 4 5; do
        if curl --fail --silent --show-error http://127.0.0.1:8080/healthz; then
            printf '\nLogRelay is running on http://127.0.0.1:8080\n'
            printf 'Next: configure Caddy or Nginx to proxy your HTTPS domain to this address.\n'
            exit 0
        fi
        sleep 1
    done
    printf 'Service did not pass its health check. Run: journalctl -u logrelay-relay -n 100\n' >&2
    exit 1
fi

printf 'Updated the binary and service definition. Existing %s was preserved.\n' "$CONFIG"
printf 'Review the configuration, then run: systemctl restart logrelay-relay\n'
