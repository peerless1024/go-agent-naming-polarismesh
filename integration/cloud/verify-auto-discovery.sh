#!/usr/bin/env bash

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${SCRIPT_DIR}/lib.sh"
SERVER="${POLARIS_SERVER:-}"
NAMESPACE="${POLARIS_E2E_NAMESPACE:-go-agent-naming-e2e}"
RUN_ID="${POLARIS_E2E_RUN_ID:-}"
REQUEST_TIMEOUT="${POLARIS_E2E_TIMEOUT:-30s}"
TOTAL_TIMEOUT="${POLARIS_E2E_TOTAL_TIMEOUT:-10m}"
GRPC_PORT="${POLARIS_GRPC_PORT:-8091}"
HTTP_PORT="${POLARIS_HTTP_PORT:-8090}"
BIN_DIR="${POLARIS_E2E_BIN_DIR:-}"
LOG_DIR="${POLARIS_E2E_LOG_DIR:-${CLOUD_DIR}/.logs}"
KEEP=false
NO_BUILD=false

usage() {
    cat <<'EOF'
Usage:
  POLARIS_SERVER=host bash integration/cloud/verify-auto-discovery.sh [options]

Options:
  --server=host          Polaris host (or POLARIS_SERVER)
  --namespace=name       Polaris namespace (default go-agent-naming-e2e)
  --run-id=id            Run identifier
  --timeout=30s          Per-operation timeout
  --total-timeout=10m    Test binary timeout
  --grpc-port=8091       Polaris Discovery gRPC port
  --http-port=8090       Polaris Console HTTP port
  --bin-dir=DIR          Prebuilt integration binary directory
  --no-build             Do not build a missing binary from source
  --keep                 Keep providers and remote services after assertions
  -h, --help             Show this help

The binary is compiled with integration,polaris_agent_discovery. It uses the
real polaris-go AgentDiscoveryAPI from go.mod, registers two real A2A
providers, searches the server catalog, invokes the selected provider, and
verifies invalidation, hop limits, and lazy SubAgent handoff.

Tokens are optional because Polaris authentication is disabled by default.
When authentication is enabled, set POLARIS_TOKEN and, if the deployment uses
separate credentials, POLARIS_CONSOLE_TOKEN and POLARIS_SERVICE_TOKEN. Tokens
are read only from the environment and never accepted as command-line
arguments.

For cloud runs that must survive SSH disconnection, use
integration/cloud/run-retained.sh --suite=a2a-auto-discovery instead of --keep.
EOF
}

die() {
    printf '[auto-discovery] FAIL: %s\n' "$*" >&2
    exit 2
}

while (($# > 0)); do
    case "$1" in
        --server=*) SERVER="${1#*=}"; shift ;;
        --server) (($# >= 2)) || die "$1 requires a value"; SERVER="$2"; shift 2 ;;
        --namespace=*) NAMESPACE="${1#*=}"; shift ;;
        --namespace) (($# >= 2)) || die "$1 requires a value"; NAMESPACE="$2"; shift 2 ;;
        --run-id=*) RUN_ID="${1#*=}"; shift ;;
        --run-id) (($# >= 2)) || die "$1 requires a value"; RUN_ID="$2"; shift 2 ;;
        --timeout=*) REQUEST_TIMEOUT="${1#*=}"; shift ;;
        --timeout) (($# >= 2)) || die "$1 requires a value"; REQUEST_TIMEOUT="$2"; shift 2 ;;
        --total-timeout=*) TOTAL_TIMEOUT="${1#*=}"; shift ;;
        --total-timeout) (($# >= 2)) || die "$1 requires a value"; TOTAL_TIMEOUT="$2"; shift 2 ;;
        --grpc-port=*) GRPC_PORT="${1#*=}"; shift ;;
        --grpc-port) (($# >= 2)) || die "$1 requires a value"; GRPC_PORT="$2"; shift 2 ;;
        --http-port=*) HTTP_PORT="${1#*=}"; shift ;;
        --http-port) (($# >= 2)) || die "$1 requires a value"; HTTP_PORT="$2"; shift 2 ;;
        --bin-dir=*) BIN_DIR="${1#*=}"; shift ;;
        --bin-dir) (($# >= 2)) || die "$1 requires a value"; BIN_DIR="$2"; shift 2 ;;
        --no-build) NO_BUILD=true; shift ;;
        --keep) KEEP=true; shift ;;
        -h|--help) usage; exit 0 ;;
        *) die "unknown option: $1" ;;
    esac
done

[[ -n "${SERVER}" ]] || die "POLARIS_SERVER or --server is required"
[[ "${SERVER}" != *://* && "${SERVER}" != *:* ]] ||
    die "server must be a host or IP without scheme and port"
[[ -n "${NAMESPACE}" ]] || die "namespace must not be empty"
for port in "${GRPC_PORT}" "${HTTP_PORT}"; do
    [[ "${port}" =~ ^[0-9]+$ ]] || die "invalid port: ${port}"
    ((port >= 1 && port <= 65535)) || die "port out of range: ${port}"
done

if [[ -z "${RUN_ID}" ]]; then
    RUN_ID="$(date '+%Y%m%d-%H%M%S')-$$"
fi
[[ "${RUN_ID}" =~ ^[A-Za-z0-9._-]+$ ]] || die "invalid run ID: ${RUN_ID}"

package_target=""
if [[ -f "${ROOT_DIR}/PACKAGE-INFO.txt" ]]; then
    package_target="$(awk -F= '$1 == "target" {print $2}' "${ROOT_DIR}/PACKAGE-INFO.txt")"
fi
host_os="$(uname -s | tr '[:upper:]' '[:lower:]')"
host_arch="$(uname -m)"
case "${host_arch}" in
    x86_64|amd64) host_arch="amd64" ;;
    arm64|aarch64) host_arch="arm64" ;;
esac
host_target="${host_os}/${host_arch}"
if [[ -n "${package_target}" && "${package_target}" != "${host_target}" ]]; then
    die "binary package target is ${package_target}, current host is ${host_target}"
fi

[[ -n "${BIN_DIR}" ]] || BIN_DIR="${ROOT_DIR}/integration/bin/${host_os}-${host_arch}"
[[ "${BIN_DIR}" == /* ]] || BIN_DIR="${ROOT_DIR}/${BIN_DIR}"
binary="${BIN_DIR}/a2a-auto-discovery.test"

if [[ ! -x "${binary}" ]]; then
    if [[ "${NO_BUILD}" == "true" ]]; then
        die "binary not found or not executable: ${binary}"
    fi
    if [[ -f "${ROOT_DIR}/PACKAGE-INFO.txt" ]]; then
        die "cloud package is missing ${binary}"
    fi
    go_bin="${GO_BIN:-go}"
    command -v "${go_bin}" >/dev/null 2>&1 || die "Go is required to build ${binary}: ${go_bin}"
    command -v make >/dev/null 2>&1 || die "make is required to build ${binary}"
    printf '[auto-discovery] building %s for %s\n' "${binary}" "${host_target}"
    make -C "${ROOT_DIR}/integration" build-auto-discovery \
        TARGET="${host_target}" \
        BIN_DIR="${BIN_DIR}" \
        GO="${go_bin}"
fi
[[ -x "${binary}" ]] || die "binary not found or not executable: ${binary}"

mkdir -p "${LOG_DIR}"
LOG_DIR="$(cd "${LOG_DIR}" && pwd)"
LOG_FILE="${LOG_DIR}/${RUN_ID}-auto-discovery.log"
WORK_DIR="${LOG_DIR}/${RUN_ID}-auto-discovery-run"
PROCESS_LOG_DIR="${WORK_DIR}/log"
PROCESS_LOG_FILE="${PROCESS_LOG_DIR}/a2a-auto-discovery.log"
mkdir -p "${WORK_DIR}" "${PROCESS_LOG_DIR}"
WORK_DIR="$(cd "${WORK_DIR}" && pwd)"
PROCESS_LOG_DIR="${WORK_DIR}/log"
PROCESS_LOG_FILE="${PROCESS_LOG_DIR}/a2a-auto-discovery.log"

export POLARIS_SERVER="${SERVER}"
export POLARIS_GRPC_PORT="${GRPC_PORT}"
export POLARIS_HTTP_PORT="${HTTP_PORT}"
export POLARIS_E2E_NAMESPACE="${NAMESPACE}"
export POLARIS_E2E_RUN_ID="${RUN_ID}"
export POLARIS_E2E_TIMEOUT="${REQUEST_TIMEOUT}"
export POLARIS_E2E_BIN_DIR="${BIN_DIR}"
export POLARIS_E2E_CASE_ROOT="${WORK_DIR}"
auth_mode="disabled"
if [[ -n "${POLARIS_TOKEN:-}${POLARIS_CONSOLE_TOKEN:-}${POLARIS_SERVICE_TOKEN:-}" ]]; then
    auth_mode="configured"
fi
if [[ "${KEEP}" == "true" ]]; then
    export POLARIS_E2E_KEEP=1
else
    export POLARIS_E2E_KEEP=0
fi

test_args=(
    -test.count=1
    -test.v
    "-test.timeout=${TOTAL_TIMEOUT}"
    '-test.run=^TestA2AAutoDiscoverySearchInvalidationAndInvocation$'
)

printf '[auto-discovery] server=%s grpc=%s http=%s namespace=%s run=%s\n' \
    "${SERVER}" "${GRPC_PORT}" "${HTTP_PORT}" "${NAMESPACE}" "${RUN_ID}"
printf '[auto-discovery] auth=%s\n' "${auth_mode}"
printf '[auto-discovery] binary=%s\n' "${binary}"
printf '[auto-discovery] log=%s\n' "${LOG_FILE}"
printf '[auto-discovery] process_log=%s\n' "${PROCESS_LOG_FILE}"
printf '[auto-discovery] workdir=%s\n' "${WORK_DIR}"
if [[ "${KEEP}" == "true" ]]; then
    printf '[auto-discovery] KEEP enabled; stop with Ctrl+C or integration/cloud/cleanup.sh --run-id=%s\n' \
        "${RUN_ID}"
fi

cd "${WORK_DIR}"
set +e
{
    printf 'started_at=%s\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')"
    printf 'server=%s grpc_port=%s http_port=%s namespace=%s run_id=%s\n' \
        "${SERVER}" "${GRPC_PORT}" "${HTTP_PORT}" "${NAMESPACE}" "${RUN_ID}"
    printf 'auth=%s\n' "${auth_mode}"
    "${binary}" "${test_args[@]}"
} 2>&1 | tee "${LOG_FILE}" "${PROCESS_LOG_FILE}"
status="${PIPESTATUS[0]}"
set -e

printf '[auto-discovery] log: %s\n' "${LOG_FILE}" >&2
if ((status != 0)); then
    printf '[auto-discovery] cleanup after interruption: bash integration/cloud/cleanup.sh --run-id=%s --delete-services --force --polaris-server=%s --polaris-http-port=%s --namespace=%s\n' \
        "${RUN_ID}" "${SERVER}" "${HTTP_PORT}" "${NAMESPACE}" >&2
fi
exit "${status}"
