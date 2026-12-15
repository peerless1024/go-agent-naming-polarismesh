#!/bin/bash

set -euo pipefail

COMMON_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../internal/scripts" && pwd)"
source "${COMMON_DIR}/cleanup_common.sh"

cleanup_init monitoring
cleanup_add_service "${MONITORING_AGENT_SERVICE:-trpc.polaris.examples.monitoring.agent}"

cleanup_usage() {
    cat <<'EOF'
Usage: ./examples/monitoring/cleanup.sh [options]
  -f, --force                 apply without prompting
  --dry-run                   query and print the planned cleanup
  --delete-service            delete the question-mode Agent service and its instances
  --polaris-server HOST       required with --delete-service
  --polaris-http-port PORT    Console HTTP port (default 8090)
  --namespace NAME            Polaris namespace
  --service NAME              Agent service name
  --polaris-token TOKEN       Console token

Question mode registers the LLM Agent under trpc.polaris.examples.monitoring.agent
by default. Deterministic replay mode registers no services.
EOF
}

cleanup_parse_args "$@"
cleanup_run
