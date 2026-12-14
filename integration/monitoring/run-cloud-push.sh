#!/usr/bin/env bash
# Run the real Agent and MCP examples against Polaris and verify that the
# caller receives durable acknowledgements for separate Agent and MCP v2 batches.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${SCRIPT_DIR}/lib.sh"

usage() {
    cat <<'EOF'
Usage: ./run-cloud-push.sh --pushgateway-address URL [options]

Uses packaged binaries when ./bin exists. Registers one real Agent and one
real MCP Server in Polaris, invokes them through the real A2A resolver and MCP
pool, then verifies the v2 batches acknowledged by the remote Pushgateway.

Example:
  POLARIS_SERVER=<host> \
  ./run-cloud-push.sh \
    --pushgateway-address http://pushgateway.example:9091

When Polaris authentication is enabled, also set POLARIS_TOKEN,
POLARIS_SERVICE_TOKEN, and POLARIS_CONSOLE_TOKEN.

Mixed failure and latency scenario:
  POLARIS_SERVER=<host> \
  ./run-cloud-push.sh --scenario mixed \
    --pushgateway-address http://pushgateway.example:9091
EOF
    common_usage
}

parse_common_args "$@"
if [[ "${SHOW_HELP}" == "true" ]]; then
    usage
    exit 0
fi

validate_common
[[ -n "${PUSHGATEWAY_ADDRESS}" ]] ||
    die "--pushgateway-address or POLARIS_PUSHGATEWAY_ADDRESS is required"
[[ "${PUSHGATEWAY_ADDRESS}" == http://* ||
    "${PUSHGATEWAY_ADDRESS}" == https://* ]] ||
    die "Pushgateway address must start with http:// or https://"

init_run push
resolve_binaries
start_push_relay
ensure_remote_resources
write_runtime_config push
start_providers
start_caller
poll_push_metrics
