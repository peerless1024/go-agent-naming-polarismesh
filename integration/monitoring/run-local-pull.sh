#!/usr/bin/env bash
# Run the real Agent and MCP examples against Polaris and verify the caller's
# Prometheus pull endpoint. The remote services are removed by default.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${SCRIPT_DIR}/lib.sh"

usage() {
    cat <<'EOF'
Usage: ./run-local-pull.sh [options]

Builds the example binaries when they are not already packaged, registers one
real Agent and one real MCP Server in Polaris, invokes them through the real
A2A resolver and MCP pool, then verifies the caller's GET /metrics output.

Example:
  POLARIS_SERVER=<host> \
  ./run-local-pull.sh

When Polaris authentication is enabled, also set POLARIS_TOKEN,
POLARIS_SERVICE_TOKEN, and POLARIS_CONSOLE_TOKEN.

Mixed failure and latency scenario:
  POLARIS_SERVER=<host> \
  ./run-local-pull.sh --scenario mixed

Keep the providers and caller running, then replay calls with curl:
  POLARIS_SERVER=<host> \
  ./run-local-pull.sh --keep-processes

  curl -sS -X POST http://127.0.0.1:18080/trigger
  curl -fsS http://127.0.0.1:28081/metrics | grep '^upstream_rq_'
EOF
    common_usage
}

parse_common_args "$@"
if [[ "${SHOW_HELP}" == "true" ]]; then
    usage
    exit 0
fi

validate_common
init_run pull
resolve_binaries
ensure_remote_resources
write_runtime_config pull
start_providers
poll_pull_metrics &
PULL_POLL_PID=$!
start_caller
wait "${PULL_POLL_PID}"
PULL_POLL_PID=""
