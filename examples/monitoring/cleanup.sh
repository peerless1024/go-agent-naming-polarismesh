#!/bin/bash

set -euo pipefail

COMMON_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../internal/scripts" && pwd)"
source "${COMMON_DIR}/cleanup_common.sh"

cleanup_init monitoring
cleanup_add_service "${MONITORING_AGENT_SERVICE:-trpc.polaris.examples.monitoring.agent}"
cleanup_add_service "${MONITORING_MCP_SERVICE:-trpc.polaris.examples.monitoring.mcp}" true

cleanup_usage() {
    cat <<'EOF'
Usage: ./examples/monitoring/cleanup.sh [options]
  -f, --force                 apply without prompting
  --dry-run                   query and print the planned cleanup
  --delete-service            delete the Agent and MCP services and their instances
  --polaris-server HOST       required with --delete-service
  --polaris-http-port PORT    Console HTTP port (default 8090)
  --namespace NAME            Polaris namespace
  --service NAME              additional service name
  --polaris-token TOKEN       Console token

By default this removes the AI_AGENT service trpc.polaris.examples.monitoring.agent
and the MCP service trpc.polaris.examples.monitoring.mcp with its Service Contract.
Override them with MONITORING_AGENT_SERVICE and MONITORING_MCP_SERVICE. Deterministic
replay mode registers no services.
EOF
}

cleanup_parse_args "$@"
cleanup_run
