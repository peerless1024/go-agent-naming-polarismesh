#!/usr/bin/env bash
# Shared helpers for real Polaris monitoring verification.
#
# The local runner validates the caller's Prometheus pull endpoint. The cloud
# runner validates the two v2 Pushgateway groups produced by the same caller.
# Tokens are read from environment variables and are never written to state,
# logs, or packaged materials.

set -euo pipefail

MONITORING_SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MONITORING_REPO_ROOT="$(cd "${MONITORING_SCRIPT_DIR}/../.." && pwd)"
MONITORING_OWNER="trpc-agent-naming-polarismesh-examples"

MONITORING_MODE=""
SCENARIO="${SCENARIO:-success}"
POLARIS_SERVER="${POLARIS_SERVER:-}"
POLARIS_GRPC_PORT="${POLARIS_GRPC_PORT:-8091}"
POLARIS_HTTP_PORT="${POLARIS_HTTP_PORT:-8090}"
POLARIS_TOKEN="${POLARIS_TOKEN:-}"
POLARIS_SERVICE_TOKEN="${POLARIS_SERVICE_TOKEN:-${POLARIS_TOKEN}}"
POLARIS_CONSOLE_TOKEN="${POLARIS_CONSOLE_TOKEN:-${POLARIS_TOKEN}}"
NAMESPACE="${NAMESPACE:-go-agent-naming-examples}"
RUN_ID="${RUN_ID:-}"
AGENT_SERVICE="${AGENT_SERVICE:-}"
MCP_SERVICE="${MCP_SERVICE:-}"
HOST="${HOST:-}"
TRIGGER_ADDR="${TRIGGER_ADDR:-}"
CALL_TIMEOUT="${CALL_TIMEOUT:-15s}"
METRICS_PORT="${METRICS_PORT:-28081}"
METRICS_INTERVAL="${METRICS_INTERVAL:-15s}"
PUSHGATEWAY_ADDRESS="${POLARIS_PUSHGATEWAY_ADDRESS:-}"
PUSHGATEWAY_TOKEN="${PUSHGATEWAY_TOKEN:-}"
VERIFY_TIMEOUT="${VERIFY_TIMEOUT:-90s}"
LOG_BASE="${LOG_BASE:-${MONITORING_SCRIPT_DIR}/.logs}"
BIN_DIR="${BIN_DIR:-}"
GO_BIN="${GO_BIN:-go}"
KEEP_REMOTE=false
KEEP_PROCESSES="${KEEP_PROCESSES:-false}"
REMOTE_CLEANUP_DRY_RUN=false
DEBUG=false
SHOW_HELP=false

RUN_DIR=""
RUN_LOG=""
STATE_FILE=""
RUN_OWNER=""
MCP_CONTRACT_VERSION=""
OWNED_AGENT=""
OWNED_MCP=""
PROCESS_FILE=""
CONFIG_FILE=""
AGENT_BIN=""
MCP_BIN=""
CALLER_BIN=""
SCENARIO_ENDPOINTS_BIN=""
SCENARIO_CALLER_BIN=""
PUSH_RELAY_BIN=""
CLEANUP_DONE=false
FINAL_RC=0
PULL_POLL_PID=""

PROCESS_PIDS=()
PROCESS_ROLES=()
PROCESS_LOGS=()
PROCESS_STARTS=()
PROCESS_COMMANDS=()

log_info() { printf '[INFO] %s\n' "$*"; }
log_ok() { printf '[OK] %s\n' "$*"; }
log_warn() { printf '[WARN] %s\n' "$*" >&2; }
log_err() { printf '[ERROR] %s\n' "$*" >&2; }

die() {
    log_err "$*"
    exit 1
}

if [[ -f "${MONITORING_SCRIPT_DIR}/lib/cleanup_common.sh" ]]; then
    # shellcheck source=lib/cleanup_common.sh
    source "${MONITORING_SCRIPT_DIR}/lib/cleanup_common.sh"
elif [[ -f "${MONITORING_REPO_ROOT}/internal/scripts/cleanup_common.sh" ]]; then
    # shellcheck source=../../internal/scripts/cleanup_common.sh
    source "${MONITORING_REPO_ROOT}/internal/scripts/cleanup_common.sh"
else
    die "cleanup_common.sh not found"
fi

if [[ ! -f "${MONITORING_SCRIPT_DIR}/scenario.sh" ]]; then
    die "scenario.sh not found"
fi
# shellcheck source=scenario.sh
source "${MONITORING_SCRIPT_DIR}/scenario.sh"

require_bin() {
    command -v "$1" >/dev/null 2>&1 || die "required command not found: $1"
}

duration_seconds() {
    local value="$1"
    if [[ "${value}" =~ ^[0-9]+$ ]]; then
        printf '%s\n' "${value}"
    elif [[ "${value}" =~ ^([0-9]+)s$ ]]; then
        printf '%s\n' "${BASH_REMATCH[1]}"
    elif [[ "${value}" =~ ^([0-9]+)m$ ]]; then
        printf '%s\n' "$((BASH_REMATCH[1] * 60))"
    elif [[ "${value}" =~ ^([0-9]+)h$ ]]; then
        printf '%s\n' "$((BASH_REMATCH[1] * 3600))"
    else
        die "invalid duration: ${value}"
    fi
}

parse_common_args() {
    while [[ $# -gt 0 ]]; do
        case "$1" in
            --polaris-server)
                POLARIS_SERVER="${2:-}"
                shift 2
                ;;
            --polaris-server=*)
                POLARIS_SERVER="${1#*=}"
                shift
                ;;
            --polaris-grpc-port)
                POLARIS_GRPC_PORT="${2:-}"
                shift 2
                ;;
            --polaris-grpc-port=*)
                POLARIS_GRPC_PORT="${1#*=}"
                shift
                ;;
            --polaris-http-port)
                POLARIS_HTTP_PORT="${2:-}"
                shift 2
                ;;
            --polaris-http-port=*)
                POLARIS_HTTP_PORT="${1#*=}"
                shift
                ;;
            --namespace)
                NAMESPACE="${2:-}"
                shift 2
                ;;
            --namespace=*)
                NAMESPACE="${1#*=}"
                shift
                ;;
            --run-id)
                RUN_ID="${2:-}"
                shift 2
                ;;
            --run-id=*)
                RUN_ID="${1#*=}"
                shift
                ;;
            --agent-service)
                AGENT_SERVICE="${2:-}"
                shift 2
                ;;
            --agent-service=*)
                AGENT_SERVICE="${1#*=}"
                shift
                ;;
            --mcp-service)
                MCP_SERVICE="${2:-}"
                shift 2
                ;;
            --mcp-service=*)
                MCP_SERVICE="${1#*=}"
                shift
                ;;
            --host)
                HOST="${2:-}"
                shift 2
                ;;
            --host=*)
                HOST="${1#*=}"
                shift
                ;;
            --timeout)
                CALL_TIMEOUT="${2:-}"
                shift 2
                ;;
            --timeout=*)
                CALL_TIMEOUT="${1#*=}"
                shift
                ;;
            --metrics-port)
                METRICS_PORT="${2:-}"
                shift 2
                ;;
            --metrics-port=*)
                METRICS_PORT="${1#*=}"
                shift
                ;;
            --metrics-interval)
                METRICS_INTERVAL="${2:-}"
                shift 2
                ;;
            --metrics-interval=*)
                METRICS_INTERVAL="${1#*=}"
                shift
                ;;
            --pushgateway-address)
                PUSHGATEWAY_ADDRESS="${2:-}"
                shift 2
                ;;
            --pushgateway-address=*)
                PUSHGATEWAY_ADDRESS="${1#*=}"
                shift
                ;;
            --scenario)
                SCENARIO="${2:-}"
                shift 2
                ;;
            --scenario=*)
                SCENARIO="${1#*=}"
                shift
                ;;
            --verify-timeout)
                VERIFY_TIMEOUT="${2:-}"
                shift 2
                ;;
            --verify-timeout=*)
                VERIFY_TIMEOUT="${1#*=}"
                shift
                ;;
            --log-dir)
                LOG_BASE="${2:-}"
                shift 2
                ;;
            --log-dir=*)
                LOG_BASE="${1#*=}"
                shift
                ;;
            --bin-dir)
                BIN_DIR="${2:-}"
                shift 2
                ;;
            --bin-dir=*)
                BIN_DIR="${1#*=}"
                shift
                ;;
            --keep-remote)
                KEEP_REMOTE=true
                shift
                ;;
            --keep-processes)
                KEEP_PROCESSES=true
                shift
                ;;
            --trigger-addr)
                TRIGGER_ADDR="${2:-}"
                shift 2
                ;;
            --trigger-addr=*)
                TRIGGER_ADDR="${1#*=}"
                shift
                ;;
            --keep-pushgateway)
                # Compatibility with older monitoring bundles.
                shift
                ;;
            --debug)
                DEBUG=true
                shift
                ;;
            -h|--help)
                SHOW_HELP=true
                shift
                ;;
            *)
                die "unknown option: $1"
                ;;
        esac
    done
    if [[ "${KEEP_PROCESSES}" == "true" && -z "${TRIGGER_ADDR}" ]]; then
        TRIGGER_ADDR="127.0.0.1:18080"
    fi
}

validate_common() {
    require_bin curl
    require_bin jq
    require_bin awk
    require_bin ps

    [[ -n "${POLARIS_SERVER}" ]] ||
        die "--polaris-server or POLARIS_SERVER is required"
    [[ "${POLARIS_SERVER}" != *"://"* ]] ||
        die "POLARIS_SERVER must be a host or IP without a URL scheme"
    [[ "${POLARIS_SERVER}" != *"/"* ]] ||
        die "POLARIS_SERVER must not contain a path"
    [[ "${POLARIS_SERVER}" != *":"* ]] ||
        die "POLARIS_SERVER must not contain a port; use --polaris-grpc-port and --polaris-http-port"
    [[ "${POLARIS_GRPC_PORT}" =~ ^[0-9]+$ ]] ||
        die "invalid Polaris gRPC port: ${POLARIS_GRPC_PORT}"
    [[ "${POLARIS_HTTP_PORT}" =~ ^[0-9]+$ ]] ||
        die "invalid Polaris HTTP port: ${POLARIS_HTTP_PORT}"
    ((POLARIS_GRPC_PORT > 0 && POLARIS_GRPC_PORT <= 65535)) ||
        die "Polaris gRPC port is out of range: ${POLARIS_GRPC_PORT}"
    ((POLARIS_HTTP_PORT > 0 && POLARIS_HTTP_PORT <= 65535)) ||
        die "Polaris HTTP port is out of range: ${POLARIS_HTTP_PORT}"
    [[ "${METRICS_PORT}" =~ ^[0-9]+$ ]] ||
        die "invalid metrics port: ${METRICS_PORT}"
    ((METRICS_PORT > 0 && METRICS_PORT <= 65535)) ||
        die "metrics port is out of range: ${METRICS_PORT}"
    [[ -n "${NAMESPACE}" ]] || die "namespace must not be empty"
    if [[ -n "${TRIGGER_ADDR}" ]]; then
        [[ "${TRIGGER_ADDR}" == *:* ]] ||
            die "trigger address must be HOST:PORT: ${TRIGGER_ADDR}"
        local trigger_host="${TRIGGER_ADDR%:*}"
        trigger_host="${trigger_host#[}"
        trigger_host="${trigger_host%]}"
        if [[ "${trigger_host}" != "localhost" && "${trigger_host}" != "::1" &&
            "${trigger_host}" != 127.* ]]; then
            die "--trigger-addr must bind a loopback host, got: ${TRIGGER_ADDR}"
        fi
    fi
    [[ "${SCENARIO}" == "success" || "${SCENARIO}" == "mixed" ]] ||
        die "scenario must be success or mixed"

    if [[ -z "${RUN_ID}" ]]; then
        RUN_ID="$(date '+%Y%m%d-%H%M%S')"
    fi
    [[ "${RUN_ID}" =~ ^[A-Za-z0-9._-]+$ && "${RUN_ID}" != "." && "${RUN_ID}" != ".." ]] ||
        die "run ID may contain only letters, digits, dots, underscores, and hyphens"

    if [[ -z "${AGENT_SERVICE}" ]]; then
        AGENT_SERVICE="gan-monitor-${RUN_ID}-agent"
    fi
    if [[ -z "${MCP_SERVICE}" ]]; then
        MCP_SERVICE="gan-monitor-${RUN_ID}-mcp"
    fi
    [[ "${AGENT_SERVICE}" =~ ^[A-Za-z0-9._-]+$ ]] ||
        die "invalid Agent service name: ${AGENT_SERVICE}"
    [[ "${MCP_SERVICE}" =~ ^[A-Za-z0-9._-]+$ ]] ||
        die "invalid MCP service name: ${MCP_SERVICE}"
    [[ "${AGENT_SERVICE}" != "${MCP_SERVICE}" ]] ||
        die "Agent and MCP service names must differ"

    duration_seconds "${CALL_TIMEOUT}" >/dev/null
    duration_seconds "${METRICS_INTERVAL}" >/dev/null
    duration_seconds "${VERIFY_TIMEOUT}" >/dev/null

    POLARIS_SERVICE_TOKEN="${POLARIS_SERVICE_TOKEN:-${POLARIS_TOKEN}}"
    POLARIS_CONSOLE_TOKEN="${POLARIS_CONSOLE_TOKEN:-${POLARIS_TOKEN}}"
    export POLARIS_SERVER POLARIS_GRPC_PORT POLARIS_HTTP_PORT
    export POLARIS_TOKEN POLARIS_SERVICE_TOKEN POLARIS_CONSOLE_TOKEN
    export POLARIS_PUSHGATEWAY_ADDRESS="${PUSHGATEWAY_ADDRESS}"

    if [[ -n "${POLARIS_TOKEN}" || -n "${POLARIS_SERVICE_TOKEN}" ||
        -n "${POLARIS_CONSOLE_TOKEN}" ]]; then
        log_info "Polaris authentication: enabled"
    else
        log_info "Polaris authentication: disabled"
    fi
}

init_run() {
    MONITORING_MODE="$1"
    [[ -n "${MONITORING_MODE}" ]] || die "monitoring mode is required"

    RUN_DIR="${LOG_BASE}/${RUN_ID}-${MONITORING_MODE}"
    mkdir -p "${LOG_BASE}"
    mkdir "${RUN_DIR}" || die "cannot create a new run directory: ${RUN_DIR}"
    RUN_DIR="$(cd "${RUN_DIR}" && pwd)"
    local run_nonce
    run_nonce="$(LC_ALL=C od -An -tx1 -N16 /dev/urandom | tr -d '[:space:]')"
    [[ "${run_nonce}" =~ ^[[:xdigit:]]{32}$ ]] || die "cannot generate monitoring run identity"
    RUN_OWNER="${MONITORING_OWNER}:${run_nonce}"
    MCP_CONTRACT_VERSION="1.0.0+${run_nonce}"
    RUN_LOG="${RUN_DIR}/run.log"
    STATE_FILE="${RUN_DIR}/state.env"
    PROCESS_FILE="${RUN_DIR}/processes.tsv"
    CONFIG_FILE="${RUN_DIR}/monitoring-${MONITORING_MODE}.yaml"

    exec > >(tee -a "${RUN_LOG}") 2>&1
    trap on_exit EXIT

    write_state
    log_info "run ID: ${RUN_ID}"
    log_info "mode: ${MONITORING_MODE}"
    log_info "scenario: ${SCENARIO}"
    log_info "Polaris: ${POLARIS_SERVER}:${POLARIS_GRPC_PORT} (Console :${POLARIS_HTTP_PORT})"
    log_info "namespace: ${NAMESPACE}"
    log_info "Agent service: ${AGENT_SERVICE}"
    log_info "MCP service: ${MCP_SERVICE}"
    log_info "log directory: ${RUN_DIR}"
}

write_state() {
    {
        printf 'MODE=%q\n' "${MONITORING_MODE}"
        printf 'SCENARIO=%q\n' "${SCENARIO}"
        printf 'RUN_ID=%q\n' "${RUN_ID}"
        printf 'RUN_DIR=%q\n' "${RUN_DIR}"
        printf 'POLARIS_SERVER=%q\n' "${POLARIS_SERVER}"
        printf 'POLARIS_GRPC_PORT=%q\n' "${POLARIS_GRPC_PORT}"
        printf 'POLARIS_HTTP_PORT=%q\n' "${POLARIS_HTTP_PORT}"
        printf 'NAMESPACE=%q\n' "${NAMESPACE}"
        printf 'AGENT_SERVICE=%q\n' "${AGENT_SERVICE}"
        printf 'MCP_SERVICE=%q\n' "${MCP_SERVICE}"
        printf 'MONITORING_OWNER=%q\n' "${MONITORING_OWNER}"
        printf 'RUN_OWNER=%q\n' "${RUN_OWNER}"
        printf 'MCP_CONTRACT_VERSION=%q\n' "${MCP_CONTRACT_VERSION}"
        printf 'OWNED_AGENT=%q\n' "${OWNED_AGENT}"
        printf 'OWNED_MCP=%q\n' "${OWNED_MCP}"
        printf 'PUSHGATEWAY_ADDRESS=%q\n' "${PUSHGATEWAY_ADDRESS}"
        printf 'KEEP_REMOTE=%q\n' "${KEEP_REMOTE}"
        printf 'KEEP_PROCESSES=%q\n' "${KEEP_PROCESSES}"
        printf 'TRIGGER_ADDR=%q\n' "${TRIGGER_ADDR}"
    } > "${STATE_FILE}.tmp" && mv -f "${STATE_FILE}.tmp" "${STATE_FILE}"
}

resolve_binaries() {
    local candidate
    if [[ "${SCENARIO}" == "mixed" ]]; then
        resolve_scenario_binaries
        return 0
    fi
    if [[ -n "${BIN_DIR}" ]]; then
        candidate="${BIN_DIR}"
    elif [[ -x "${MONITORING_SCRIPT_DIR}/bin/agent-provider" &&
        -x "${MONITORING_SCRIPT_DIR}/bin/mcp-server" &&
        -x "${MONITORING_SCRIPT_DIR}/bin/monitoring-caller" ]]; then
        candidate="${MONITORING_SCRIPT_DIR}/bin"
    else
        candidate="${MONITORING_SCRIPT_DIR}/.build/bin"
        mkdir -p "${candidate}"
        candidate="$(cd "${candidate}" && pwd)"
        [[ -f "${MONITORING_REPO_ROOT}/go.mod" ]] ||
            die "go.mod not found; provide --bin-dir or use a packaged build"
        require_bin "${GO_BIN}"
        log_info "building local monitoring binaries"
        (
            cd "${MONITORING_REPO_ROOT}"
            CGO_ENABLED=0 "${GO_BIN}" build -mod=readonly -trimpath \
                -ldflags="-s -w" -o "${candidate}/agent-provider" \
                ./examples/a2a-agentcard/provider
            CGO_ENABLED=0 "${GO_BIN}" build -mod=readonly -trimpath \
                -ldflags="-s -w" -o "${candidate}/mcp-server" \
                ./examples/mcp/server
            CGO_ENABLED=0 "${GO_BIN}" build -mod=readonly -trimpath \
                -ldflags="-s -w" -o "${candidate}/monitoring-caller" \
                ./examples/monitoring
        ) > "${RUN_DIR}/build.log" 2>&1 ||
            die "failed to build monitoring binaries; inspect ${RUN_DIR}/build.log"
    fi

    [[ -d "${candidate}" ]] || die "binary directory not found: ${candidate}"
    candidate="$(cd "${candidate}" && pwd)"
    AGENT_BIN="${candidate}/agent-provider"
    MCP_BIN="${candidate}/mcp-server"
    CALLER_BIN="${candidate}/monitoring-caller"
    [[ -x "${AGENT_BIN}" ]] || die "Agent provider binary not found: ${AGENT_BIN}"
    [[ -x "${MCP_BIN}" ]] || die "MCP server binary not found: ${MCP_BIN}"
    [[ -x "${CALLER_BIN}" ]] || die "monitoring caller binary not found: ${CALLER_BIN}"
    log_info "binaries: ${candidate}"
}

console_url() {
    printf 'http://%s:%s\n' "${POLARIS_SERVER}" "${POLARIS_HTTP_PORT}"
}

api_request() {
    local method="$1"
    local path="$2"
    local payload="${3:-}"
    local args=(-sS --max-time 20 -X "${method}" -H "Content-Type: application/json")
    if [[ -n "${POLARIS_CONSOLE_TOKEN}" ]]; then
        args+=(-H "X-Polaris-Token: ${POLARIS_CONSOLE_TOKEN}")
    fi
    if [[ -n "${payload}" ]]; then
        args+=(-d "${payload}")
    fi
    curl "${args[@]}" "$(console_url)${path}"
}

api_create_success() {
    jq -e '
        (.code == 200000 or .code == 400201) and
        ([.responses[]? | select(.code != 200000 and .code != 200002 and .code != 400201)] | length == 0)
    ' >/dev/null 2>&1
}

api_delete_success() {
    jq -e '
        (.code == 200000 or .code == 200002 or .code == 400202) and
        ([.responses[]? | select(
            .code != 200000 and .code != 200002 and .code != 400202
        )] | length == 0)
    ' >/dev/null 2>&1
}

ensure_namespace() {
    local response payload
    payload="$(jq -cn --arg name "${NAMESPACE}" \
        '[{name:$name,comment:"go-agent-naming-polarismesh monitoring"}]')"
    response="$(api_request POST /naming/v1/namespaces "${payload}")" ||
        die "create namespace request failed"
    api_create_success <<<"${response}" ||
        die "create namespace failed: ${response}"
    log_ok "namespace ready: ${NAMESPACE}"
}

ensure_service() {
    local service="$1"
    local service_type="$2"
    local response payload
    [[ -n "${RUN_OWNER}" ]] || die "missing monitoring run owner"
    payload="$(jq -cn \
        --arg name "${service}" \
        --arg namespace "${NAMESPACE}" \
        --arg service_type "${service_type}" \
        --arg owner "${MONITORING_OWNER}" \
        --arg run_owner "${RUN_OWNER}" \
        '[{
            name:$name,
            namespace:$namespace,
            service_type:$service_type,
            comment:"go-agent-naming-polarismesh monitoring",
            metadata:{"examples.owner":$owner,"examples.monitoring_run":$run_owner}
        }]')"
    response="$(api_request POST /naming/v1/services "${payload}")" ||
        die "create service ${service} request failed"
    api_create_success <<<"${response}" ||
        die "create service ${service} failed: ${response}"

    response="$(api_request GET \
        "/naming/v1/services?namespace=${NAMESPACE}&name=${service}")" ||
        die "query service ${service} failed"
    monitoring_service_owned "${service}" "${service_type}" <<<"${response}" ||
        die "refuse to use unowned or incompatible service ${NAMESPACE}/${service}: ${response}"
    if [[ "${service}" == "${AGENT_SERVICE}" ]]; then
        OWNED_AGENT="${service}"
    else
        OWNED_MCP="${service}"
    fi
    write_state || die "cannot record ownership of ${NAMESPACE}/${service}"
    log_ok "service ready: ${NAMESPACE}/${service} (${service_type})"
}

monitoring_service_owned() {
    [[ -n "${RUN_OWNER}" ]] && jq -e --arg service "$1" --arg service_type "$2" --arg owner "${RUN_OWNER}" '
        .code == 200000 and
        ([.services[]? | select(
            .name == $service and .service_type == $service_type and .metadata["examples.monitoring_run"] == $owner
        )] | length == 1)
    ' >/dev/null 2>&1
}

ensure_remote_resources() {
    ensure_namespace
    ensure_service "${AGENT_SERVICE}" SERVICE_TYPE_AI_AGENT
    ensure_service "${MCP_SERVICE}" SERVICE_TYPE_MCP_SERVER
}

instance_query() {
    api_request GET \
        "/naming/v1/instances?namespace=${NAMESPACE}&service=$1"
}

wait_for_instance() {
    local service="$1"
    local identity_key="$2"
    local pid="${3:-}"
    local timeout_seconds deadline response
    timeout_seconds="$(duration_seconds "${VERIFY_TIMEOUT}")"
    deadline=$((SECONDS + timeout_seconds))
    while ((SECONDS < deadline)); do
        if [[ -n "${pid}" ]] && ! kill -0 "${pid}" 2>/dev/null; then
            die "${service} process exited before registration"
        fi
        response="$(instance_query "${service}")" || true
        if jq -e \
            --arg service "${service}" \
            --arg identity_key "${identity_key}" '
            .code == 200000 and
            ([.instances[]? | select(
                (.healthy == true or .healthy == 1) and
                ((.isolate // false) == false or .isolate == 0) and
                .metadata[$identity_key] == $service
            )] | length == 1)
        ' >/dev/null 2>&1 <<<"${response}"; then
            printf '%s\n' "${response}" > "${RUN_DIR}/${service}.instances.json"
            log_ok "healthy instance registered: ${NAMESPACE}/${service}"
            return 0
        fi
        sleep 1
    done
    die "timed out waiting for one healthy instance of ${NAMESPACE}/${service}: ${response}"
}

wait_for_mcp_contract() {
    local timeout_seconds deadline response contract_id features
    local first_tool second_tool
    if [[ "${SCENARIO}" == "mixed" ]]; then
        first_tool="search"
        second_tool="lookup"
    else
        first_tool="get_weather"
        second_tool="add"
    fi
    timeout_seconds="$(duration_seconds "${VERIFY_TIMEOUT}")"
    deadline=$((SECONDS + timeout_seconds))
    while ((SECONDS < deadline)); do
        response="$(api_request GET \
            "/naming/v1/service/contracts?namespace=${NAMESPACE}&service=${MCP_SERVICE}")" || true
        contract_id="$(jq -r --arg version "${MCP_CONTRACT_VERSION}" '
            [.data[]? | select(
                .type == "mcp" and
                .protocol == "mcp-streamable-http" and
                .version == $version and
                (.id // "") != ""
            ) | .id] | first // empty
        ' <<<"${response}" 2>/dev/null || true)"
        if [[ -n "${contract_id}" ]]; then
            features="$(api_request GET \
                "/naming/v1/service/contract/features?id=${contract_id}")" || true
            if jq -e \
                --arg first_tool "${first_tool}" \
                --arg second_tool "${second_tool}" '
                .code == 200000 and
                ([.data[]? | select(.name == $first_tool)] | length == 1) and
                ([.data[]? | select(.name == $second_tool)] | length == 1)
            ' >/dev/null 2>&1 <<<"${features}"; then
                printf '%s\n' "${response}" > "${RUN_DIR}/${MCP_SERVICE}.contracts.json"
                printf '%s\n' "${features}" > "${RUN_DIR}/${MCP_SERVICE}.features.json"
                log_ok "MCP Service Contract exposes ${first_tool} and ${second_tool}"
                return 0
            fi
        fi
        sleep 1
    done
    die "timed out waiting for the MCP Service Contract: ${response}"
}

process_command_matches() {
    local expected_name="$1"
    local command="$2"
    local token name found=false
    local -a tokens=()
    read -r -a tokens <<< "${command}"
    for token in "${tokens[@]}"; do
        name="${token##*/}"
        [[ "${name}" == "nohup" ]] && return 1
        if [[ "${name}" == "${expected_name}" ]]; then
            found=true
        fi
    done
    [[ "${found}" == "true" ]]
}

record_process() {
    local pid="$1"
    local role="$2"
    local log_file="$3"
    local start_time="$4"
    local command="$5"
    PROCESS_PIDS+=("${pid}")
    PROCESS_ROLES+=("${role}")
    PROCESS_LOGS+=("${log_file}")
    PROCESS_STARTS+=("${start_time}")
    PROCESS_COMMANDS+=("${command}")
    printf '%s\t%s\t%s\t%s\t%s\n' \
        "${pid}" "${role}" "${log_file}" "${start_time}" "${command}" >> "${PROCESS_FILE}"
}

start_process() {
    local role="$1"
    local log_file="$2"
    shift 2
    [[ $# -gt 0 ]] || die "cannot start ${role}: command is required"
    local expected_name="${1##*/}"
    local pid start_time command attempt
    if [[ "${KEEP_PROCESSES}" == "true" ]]; then
        (
            cd "${RUN_DIR}"
            exec nohup "$@" </dev/null
        ) > "${log_file}" 2>&1 &
    else
        (
            cd "${RUN_DIR}"
            exec "$@"
        ) > "${log_file}" 2>&1 &
    fi
    pid=$!
    for attempt in $(seq 1 40); do
        start_time="$(ps -p "${pid}" -o lstart= 2>/dev/null | xargs || true)"
        command="$(ps -p "${pid}" -o command= 2>/dev/null | xargs || true)"
        if [[ -n "${start_time}" && -n "${command}" ]] &&
            process_command_matches "${expected_name}" "${command}"; then
            break
        fi
        sleep 0.05
    done
    if [[ -z "${start_time}" || -z "${command}" ]] ||
        ! process_command_matches "${expected_name}" "${command}"; then
        kill "${pid}" 2>/dev/null || true
        wait "${pid}" 2>/dev/null || true
        die "cannot record ${role} process identity"
    fi
    record_process "${pid}" "${role}" "${log_file}" "${start_time}" "${command}"
    log_info "started ${role}: pid=${pid}"
}

wait_for_log() {
    local role="$1"
    local pid="$2"
    local log_file="$3"
    local pattern="$4"
    local timeout_seconds deadline
    timeout_seconds="$(duration_seconds "${VERIFY_TIMEOUT}")"
    deadline=$((SECONDS + timeout_seconds))
    while ((SECONDS < deadline)); do
        if ! kill -0 "${pid}" 2>/dev/null; then
            log_err "${role} exited before log pattern: ${pattern}"
            tail -n 80 "${log_file}" >&2 || true
            return 1
        fi
        if grep -Fq -- "${pattern}" "${log_file}" 2>/dev/null; then
            log_ok "${role} is ready"
            return 0
        fi
        sleep 1
    done
    log_err "${role} did not become ready: ${pattern}"
    tail -n 80 "${log_file}" >&2 || true
    return 1
}

start_providers() {
    if [[ "${SCENARIO}" == "mixed" ]]; then
        start_scenario_providers
        return 0
    fi
    local agent_log="${RUN_DIR}/agent-provider.log"
    local mcp_log="${RUN_DIR}/mcp-server.log"
    local agent_pid mcp_pid
    local debug_args=()
    local host_args=()
    if [[ "${DEBUG}" == "true" ]]; then
        debug_args=(-debug)
    fi
    if [[ -n "${HOST}" ]]; then
        host_args=(-host "${HOST}")
    fi

    start_process agent "${agent_log}" \
        "${AGENT_BIN}" \
        -server "${POLARIS_SERVER}" \
        -polaris-port "${POLARIS_GRPC_PORT}" \
        -namespace "${NAMESPACE}" \
        -role agent-b \
        -service "${AGENT_SERVICE}" \
        -version v1.0.0 \
        ${host_args[@]+"${host_args[@]}"} \
        -port 0 \
        -registration-port 1 \
        -timeout "${CALL_TIMEOUT}" \
        ${debug_args[@]+"${debug_args[@]}"}
    agent_pid="${PROCESS_PIDS[${#PROCESS_PIDS[@]} - 1]}"

    start_process mcp "${mcp_log}" \
        "${MCP_BIN}" \
        -service-prepared \
        -server-version "${MCP_CONTRACT_VERSION}" \
        -server "${POLARIS_SERVER}" \
        -polaris-port "${POLARIS_GRPC_PORT}" \
        -console-port "${POLARIS_HTTP_PORT}" \
        -namespace "${NAMESPACE}" \
        -service "${MCP_SERVICE}" \
        ${host_args[@]+"${host_args[@]}"} \
        -port 0 \
        -timeout "${CALL_TIMEOUT}" \
        ${debug_args[@]+"${debug_args[@]}"}
    mcp_pid="${PROCESS_PIDS[${#PROCESS_PIDS[@]} - 1]}"

    wait_for_log agent "${agent_pid}" "${agent_log}" \
        "a2a-agentcard provider ready" ||
        die "Agent provider failed to start"
    wait_for_log mcp "${mcp_pid}" "${mcp_log}" "MCP server ready" ||
        die "MCP server failed to start"
    wait_for_instance "${AGENT_SERVICE}" ai-agent-name "${agent_pid}"
    wait_for_instance "${MCP_SERVICE}" mcp-server-name "${mcp_pid}"
    wait_for_mcp_contract
}

write_runtime_config() {
    local mode="$1"
    if [[ "${mode}" == "pull" ]]; then
        cat > "${CONFIG_FILE}" <<EOF
global:
  serverConnector:
    addresses:
      - "${POLARIS_SERVER}:${POLARIS_GRPC_PORT}"
    token: "\${POLARIS_TOKEN}"
  statReporter:
    enable: true
    chain: [prometheus]
    plugin:
      prometheus:
        type: pull
        reportVersion: 2
        metricHost: 127.0.0.1
        metricPort: "${METRICS_PORT}"
        interval: ${METRICS_INTERVAL}
EOF
    elif [[ "${mode}" == "push" ]]; then
        cat > "${CONFIG_FILE}" <<EOF
global:
  serverConnector:
    addresses:
      - "${POLARIS_SERVER}:${POLARIS_GRPC_PORT}"
    token: "\${POLARIS_TOKEN}"
  statReporter:
    enable: true
    chain: [prometheus]
    plugin:
      prometheus:
        type: push
        reportVersion: 2
        pushGatewayBatchSemantics: true
        address: "\${POLARIS_PUSHGATEWAY_ADDRESS}"
        interval: ${METRICS_INTERVAL}
EOF
    else
        die "unsupported runtime config mode: ${mode}"
    fi
    log_info "runtime config: ${CONFIG_FILE}"
}

start_caller() {
    if [[ "${SCENARIO}" == "mixed" ]]; then
        start_scenario_caller
        return 0
    fi
    local caller_log="${RUN_DIR}/monitoring-caller.log"
    local caller_pid
    local trigger_args=()
    if [[ -n "${TRIGGER_ADDR}" ]]; then
        trigger_args=(-trigger-addr "${TRIGGER_ADDR}")
    fi
    start_process caller "${caller_log}" \
        "${CALLER_BIN}" \
        -config "${CONFIG_FILE}" \
        -namespace "${NAMESPACE}" \
        -agent-service "${AGENT_SERVICE}" \
        -mcp-service "${MCP_SERVICE}" \
        ${trigger_args[@]+"${trigger_args[@]}"} \
        -timeout "${CALL_TIMEOUT}"
    caller_pid="${PROCESS_PIDS[${#PROCESS_PIDS[@]} - 1]}"
    wait_for_log caller "${caller_pid}" "${caller_log}" "Calls completed" ||
        die "monitoring caller failed before completing calls"
    if [[ -n "${TRIGGER_ADDR}" ]]; then
        wait_for_log caller "${caller_pid}" "${caller_log}" "Trigger ready" ||
            die "monitoring caller trigger failed to start"
    fi
}

metric_value() {
    local file="$1"
    local metric="$2"
    local service="$3"
    local instance_type="$4"
    local method="$5"
    local tool="$6"
    local result="$7"
    local code="$8"
    local require_type="${9:-false}"
    awk \
        -v metric="${metric}" \
        -v service="${service}" \
        -v instance_type="${instance_type}" \
        -v method="${method}" \
        -v tool="${tool}" \
        -v result="${result}" \
        -v code="${code}" \
        -v require_type="${require_type}" '
        index($0, metric "{") == 1 &&
        index($1, "callee_service=\"" service "\"") > 0 &&
        index($1, "callee_method=\"" method "\"") > 0 &&
        index($1, "callee_tool=\"" tool "\"") > 0 &&
        index($1, "callee_result=\"" result "\"") > 0 &&
        index($1, "callee_result_code=\"" code "\"") > 0 &&
        index($1, "callee_instance=\"") > 0 &&
        index($1, "callee_instance=\"\"") == 0 &&
        (require_type != "true" ||
            index($1, "callee_instance_type=\"" instance_type "\"") > 0) {
            count++
            value=$NF
        }
        END {
            if (count != 1) {
                exit 1
            }
            print value
        }
    ' "${file}"
}

assert_metric_exact() {
    local file="$1"
    local metric="$2"
    local service="$3"
    local instance_type="$4"
    local method="$5"
    local tool="$6"
    local result="$7"
    local code="$8"
    local require_type="$9"
    local expected="${10}"
    local value
    value="$(metric_value "${file}" "${metric}" "${service}" "${instance_type}" \
        "${method}" "${tool}" "${result}" "${code}" "${require_type}")" || {
        log_err "missing or duplicate ${metric} series for ${service}/${method}/${tool}"
        return 1
    }
    awk -v got="${value}" -v want="${expected}" \
        'BEGIN { exit !((got + 0) == (want + 0)) }' || {
        log_err "${metric} for ${service}/${method}/${tool}: got ${value}, want ${expected}"
        return 1
    }
}

assert_metric_positive() {
    local file="$1"
    local metric="$2"
    local service="$3"
    local instance_type="$4"
    local method="$5"
    local tool="$6"
    local result="$7"
    local code="$8"
    local require_type="$9"
    local value
    value="$(metric_value "${file}" "${metric}" "${service}" "${instance_type}" \
        "${method}" "${tool}" "${result}" "${code}" "${require_type}")" || {
        log_err "missing or duplicate ${metric} series for ${service}/${method}/${tool}"
        return 1
    }
    awk -v got="${value}" 'BEGIN { exit !((got + 0) > 0) }' || {
        log_err "${metric} for ${service}/${method}/${tool}: got ${value}, want > 0"
        return 1
    }
}

verify_series() {
    local file="$1"
    local service="$2"
    local instance_type="$3"
    local method="$4"
    local tool="$5"
    local require_type="$6"
    assert_metric_exact "${file}" upstream_rq_total "${service}" \
        "${instance_type}" "${method}" "${tool}" success 0 "${require_type}" 1 || return 1
    assert_metric_exact "${file}" upstream_rq_success "${service}" \
        "${instance_type}" "${method}" "${tool}" success 0 "${require_type}" 1 || return 1
    assert_metric_exact "${file}" upstream_rq_4xx "${service}" \
        "${instance_type}" "${method}" "${tool}" success 0 "${require_type}" 0 || return 1
    assert_metric_exact "${file}" upstream_rq_5xx "${service}" \
        "${instance_type}" "${method}" "${tool}" success 0 "${require_type}" 0 || return 1
    assert_metric_positive "${file}" upstream_rq_timeout "${service}" \
        "${instance_type}" "${method}" "${tool}" success 0 "${require_type}" || return 1
    assert_metric_positive "${file}" upstream_rq_max_timeout "${service}" \
        "${instance_type}" "${method}" "${tool}" success 0 "${require_type}" || return 1
    assert_metric_positive "${file}" upstream_rq_min_timeout "${service}" \
        "${instance_type}" "${method}" "${tool}" success 0 "${require_type}" || return 1
}

verify_pull_metrics() {
    local file="$1"
    local total_lines all_lines
    total_lines="$(grep -c '^upstream_rq_total{' "${file}" || true)"
    all_lines="$(grep -c '^upstream_rq_' "${file}" || true)"
    [[ "${total_lines}" == "4" ]] || {
        log_err "pull metrics contain ${total_lines} call series, want 4"
        return 1
    }
    [[ "${all_lines}" == "28" ]] || {
        log_err "pull metrics contain ${all_lines} call samples, want 28"
        return 1
    }
    verify_series "${file}" "${AGENT_SERVICE}" agent SendMessage "" true || return 1
    verify_series "${file}" "${AGENT_SERVICE}" agent SendStreamingMessage "" true || return 1
    verify_series "${file}" "${MCP_SERVICE}" mcp tools/call get_weather true || return 1
    verify_series "${file}" "${MCP_SERVICE}" mcp tools/call add true || return 1
}

verify_push_metrics() {
    local file="$1"
    local instance_type="$2"
    local expected_series="$3"
    local total_lines all_lines
    total_lines="$(grep -c '^upstream_rq_total{' "${file}" || true)"
    all_lines="$(grep -c '^upstream_rq_' "${file}" || true)"
    [[ "${total_lines}" == "${expected_series}" ]] || {
        log_err "${instance_type} push group contains ${total_lines} call series, want ${expected_series}"
        return 1
    }
    [[ "${all_lines}" == "$((expected_series * 7))" ]] || {
        log_err "${instance_type} push group contains ${all_lines} call samples, want $((expected_series * 7))"
        return 1
    }
    if [[ "${instance_type}" == "agent" ]]; then
        verify_series "${file}" "${AGENT_SERVICE}" agent SendMessage "" false || return 1
        verify_series "${file}" "${AGENT_SERVICE}" agent SendStreamingMessage "" false || return 1
    else
        verify_series "${file}" "${MCP_SERVICE}" mcp tools/call get_weather false || return 1
        verify_series "${file}" "${MCP_SERVICE}" mcp tools/call add false || return 1
    fi
}

pull_metrics_url() {
    printf 'http://127.0.0.1:%s/metrics\n' "${METRICS_PORT}"
}

normalize_pull_snapshot() {
    local source="$1"
    local output="$2"
    grep '^upstream_rq_' "${source}" > "${output}" || true
}

pull_window_id() {
    local headers="$1"
    awk '
        tolower($1) == "x-polaris-metrics-window-id:" {
            value = $2
            sub(/\r$/, "", value)
        }
        END { print value }
    ' "${headers}"
}

capture_pull_window() {
    local run_dir="$1"
    local window_id="$2"
    local snapshot="$3"
    local ids_file="${run_dir}/pull.window-ids"
    local normalized="${run_dir}/pull.v2.snapshot"
    local window_dir="${run_dir}/pull.windows"
    local merged="${run_dir}/pull.metrics"
    local window_file window_count
    mkdir -p "${window_dir}"
    normalize_pull_snapshot "${snapshot}" "${normalized}"
    if [[ -f "${ids_file}" ]] && grep -Fxq -- "${window_id}" "${ids_file}"; then
        return 0
    fi
    printf '%s\n' "${window_id}" >> "${ids_file}"
    if [[ ! -s "${normalized}" ]]; then
        return 0
    fi
    window_count="$(grep -c . "${ids_file}")"
    window_file="${window_dir}/window-${window_count}.metrics"
    cp -f "${normalized}" "${window_file}"
    merge_pull_windows "${merged}" "${window_dir}"/window-*.metrics
}

merge_pull_windows() {
    local output="$1"
    shift
    local temporary="${output}.tmp"
    if [[ $# -eq 0 ]]; then
        : > "${output}"
        return 0
    fi
    awk '
        /^upstream_rq_/ {
            value = $NF
            key = substr($0, 1, length($0) - length(value) - 1)
            name = key
            sub(/\{.*/, "", name)
            if (!(key in values)) {
                values[key] = value
                names[key] = name
                keys[++count] = key
            } else if (name == "upstream_rq_max_timeout") {
                if (value > values[key]) {
                    values[key] = value
                }
            } else if (name == "upstream_rq_min_timeout") {
                if (value < values[key]) {
                    values[key] = value
                }
            } else {
                values[key] += value
            }
        }
        END {
            for (i = 1; i <= count; i++) {
                printf "%s %.17g\n", keys[i], values[keys[i]]
            }
        }
    ' "$@" > "${temporary}"
    mv -f "${temporary}" "${output}"
}

poll_pull_metrics() {
    local timeout_seconds deadline status file snapshot headers window_id window_count last_error verify_result
    timeout_seconds="$(duration_seconds "${VERIFY_TIMEOUT}")"
    deadline=$((SECONDS + timeout_seconds))
    file="${RUN_DIR}/pull.metrics"
    snapshot="${RUN_DIR}/pull.snapshot"
    headers="${RUN_DIR}/pull.headers"
    last_error="${RUN_DIR}/pull.verify.log"
    : > "${file}"
    : > "${last_error}"
    while ((SECONDS < deadline)); do
        rm -f "${headers}"
        status="$(curl -sS --max-time 5 -D "${headers}" -o "${snapshot}" -w '%{http_code}' \
            "$(pull_metrics_url)" 2>/dev/null || true)"
        if [[ "${status}" == "200" ]]; then
            window_id="$(pull_window_id "${headers}")"
            if [[ -z "${window_id}" ]]; then
                log_err "pull metrics response has no X-Polaris-Metrics-Window-ID"
                return 1
            fi
            capture_pull_window "${RUN_DIR}" "${window_id}" "${snapshot}"
            if [[ -s "${file}" ]]; then
                if [[ "${SCENARIO}" == "mixed" ]]; then
                    verify_result=0
                    verify_mixed_pull_metrics "${file}" > "${last_error}" 2>&1 || verify_result=$?
                else
                    verify_result=0
                    verify_pull_metrics "${file}" > "${last_error}" 2>&1 || verify_result=$?
                fi
                if [[ "${verify_result}" -eq 0 ]]; then
                    window_count="$(grep -c . "${RUN_DIR}/pull.window-ids")"
                    log_ok "pull metrics verified across ${window_count} window(s): $(pull_metrics_url)"
                    return 0
                fi
            fi
        fi
        sleep 1
    done
    log_err "timed out verifying pull metrics"
    cat "${last_error}" >&2 || true
    tail -n 80 "${file}" >&2 || true
    return 1
}

start_push_relay() {
    local bin_dir log_file="${RUN_DIR}/push-relay.log"
    if [[ -n "${BIN_DIR}" ]]; then
        bin_dir="${BIN_DIR}"
    elif [[ -d "${MONITORING_SCRIPT_DIR}/bin" ]]; then
        bin_dir="${MONITORING_SCRIPT_DIR}/bin"
    else
        bin_dir="${MONITORING_SCRIPT_DIR}/.build/bin"
        mkdir -p "${bin_dir}"
        require_bin "${GO_BIN}"
        (
            cd "${MONITORING_REPO_ROOT}"
            CGO_ENABLED=0 "${GO_BIN}" build -mod=readonly -trimpath \
                -o "${bin_dir}/push-relay" ./integration/monitoring/cmd/push-relay
        ) > "${RUN_DIR}/push-relay-build.log" 2>&1 ||
            die "failed to build push relay; inspect ${RUN_DIR}/push-relay-build.log"
    fi
    PUSH_RELAY_BIN="$(cd "${bin_dir}" && pwd)/push-relay"
    [[ -x "${PUSH_RELAY_BIN}" ]] || die "push relay binary not found: ${PUSH_RELAY_BIN}"
    PUSHGATEWAY_TOKEN="${PUSHGATEWAY_TOKEN}" start_process push-relay "${log_file}" \
        "${PUSH_RELAY_BIN}" -run-dir "${RUN_DIR}" -namespace "${NAMESPACE}" \
        -agent-service "${AGENT_SERVICE}" -mcp-service "${MCP_SERVICE}"
    wait_for_log push-relay "${PROCESS_PIDS[${#PROCESS_PIDS[@]} - 1]}" "${log_file}" "Push relay ready" ||
        die "push relay failed to start"
    POLARIS_PUSHGATEWAY_ADDRESS="$(cat "${RUN_DIR}/push-relay.address")"
    export POLARIS_PUSHGATEWAY_ADDRESS
}

poll_push_acceptance() {
    local timeout_seconds deadline agent_file mcp_file last_error
    timeout_seconds="$(duration_seconds "${VERIFY_TIMEOUT}")"
    deadline=$((SECONDS + timeout_seconds))
    agent_file="${RUN_DIR}/push-agent.accepted.json"
    mcp_file="${RUN_DIR}/push-mcp.accepted.json"
    last_error="${RUN_DIR}/push.acceptance.log"
    : > "${last_error}"
    while ((SECONDS < deadline)); do
        if [[ -s "${agent_file}" && -s "${mcp_file}" ]]; then
            if {
                jq -e '.callee_instance_type == "agent" and
                    (.gateway_status == 200 or .gateway_status == 202) and
                    .sdk_context_id != "" and .batch_id != "" and
                    .gateway_receipt == .batch_id' "${agent_file}" &&
                    jq -e '.callee_instance_type == "mcp" and
                    (.gateway_status == 200 or .gateway_status == 202) and
                    .sdk_context_id != "" and .batch_id != "" and
                    .gateway_receipt == .batch_id' "${mcp_file}"
            } > "${last_error}" 2>&1; then
                log_ok "Pushgateway accepted Agent and MCP batches"
                return 0
            fi
        fi
        sleep 1
    done
    log_err "timed out waiting for Pushgateway to accept Agent and MCP batches"
    cat "${last_error}" >&2 || true
    tail -n 40 "${RUN_DIR}/push-relay.log" >&2 || true
    return 1
}

stop_recorded_process() {
    local pid="$1"
    local role="$2"
    local expected_start="$3"
    local expected_command="$4"
    local actual_start actual_command attempt
    if ! kill -0 "${pid}" 2>/dev/null; then
        log_info "${role} process already stopped: pid=${pid}"
        return 0
    fi
    actual_start="$(ps -p "${pid}" -o lstart= 2>/dev/null | xargs || true)"
    actual_command="$(ps -p "${pid}" -o command= 2>/dev/null | xargs || true)"
    if [[ "${actual_start}" != "${expected_start}" ||
        "${actual_command}" != "${expected_command}" ]]; then
        log_warn "stale ${role} process record ignored: pid=${pid}"
        return 0
    fi
    kill -TERM "${pid}" 2>/dev/null || {
        log_warn "cannot stop ${role} process: pid=${pid}"
        return 1
    }
    for attempt in $(seq 1 40); do
        if ! kill -0 "${pid}" 2>/dev/null; then
            log_info "stopped ${role}: pid=${pid}"
            return 0
        fi
        sleep 0.25
    done
    log_warn "${role} did not stop after SIGTERM; sending SIGKILL: pid=${pid}"
    kill -KILL "${pid}" 2>/dev/null || true
    for attempt in $(seq 1 20); do
        if ! kill -0 "${pid}" 2>/dev/null; then
            log_info "stopped ${role}: pid=${pid}"
            return 0
        fi
        sleep 0.25
    done
    log_err "${role} remains alive after SIGKILL: pid=${pid}"
    return 1
}

stop_all_processes() {
    local index failed=false
    for ((index = ${#PROCESS_PIDS[@]} - 1; index >= 0; index--)); do
        if ! stop_recorded_process \
            "${PROCESS_PIDS[index]}" \
            "${PROCESS_ROLES[index]}" \
            "${PROCESS_STARTS[index]}" \
            "${PROCESS_COMMANDS[index]}"; then
            failed=true
        fi
    done
    [[ "${failed}" == "false" ]]
}

cleanup_remote_resources() {
    if [[ -z "${RUN_OWNER}" || ( -z "${OWNED_AGENT}" && -z "${OWNED_MCP}" ) ]]; then
        log_info "no confirmed Polaris services recorded for cleanup"
        return 0
    fi
    cleanup_init monitoring
    CLEANUP_NAMESPACE="${NAMESPACE}"
    CLEANUP_SERVER="${POLARIS_SERVER}"
    CLEANUP_HTTP_PORT="${POLARIS_HTTP_PORT}"
    CLEANUP_TOKEN="${POLARIS_CONSOLE_TOKEN}"
    CLEANUP_SERVICE_OWNER_KEY=examples.monitoring_run
    CLEANUP_SERVICE_OWNER="${RUN_OWNER}"
    CLEANUP_SERVICE_ALLOW_EMPTY_OWNER=false
    CLEANUP_DRY_RUN="${REMOTE_CLEANUP_DRY_RUN}"
    CLEANUP_DELETE=true
    local failed=0
    cleanup_state_ready || return 1
    if [[ -n "${OWNED_AGENT}" && "${OWNED_AGENT}" == "${AGENT_SERVICE}" ]]; then
        cleanup_delete_service "${OWNED_AGENT}" || failed=1
    fi
    if [[ -n "${OWNED_MCP}" && "${OWNED_MCP}" == "${MCP_SERVICE}" ]]; then
        CLEANUP_CONTRACT_NAME=mcp
        CLEANUP_CONTRACT_PROTOCOL=mcp-streamable-http
        if [[ -n "${MCP_CONTRACT_VERSION}" ]]; then
            CLEANUP_CONTRACT_VERSION="${MCP_CONTRACT_VERSION}"
            cleanup_delete_service "${OWNED_MCP}" true || failed=1
        else
            cleanup_delete_service "${OWNED_MCP}" || failed=1
        fi
    fi
    return "${failed}"
}

archive_run() {
    local archive parent
    [[ -n "${RUN_DIR}" && -d "${RUN_DIR}" ]] || return 0
    parent="$(dirname "${RUN_DIR}")"
    if command -v zip >/dev/null 2>&1; then
        archive="${RUN_DIR}.zip"
        rm -f "${archive}"
        (cd "${parent}" && COPYFILE_DISABLE=1 zip -rq "${archive}" "$(basename "${RUN_DIR}")")
    else
        archive="${RUN_DIR}.tar.gz"
        rm -f "${archive}"
        tar -czf "${archive}" -C "${parent}" "$(basename "${RUN_DIR}")"
    fi
    log_info "run archive: ${archive}"
}

on_exit() {
    local rc=$?
    local cleanup_failed=false
    local index
    trap - EXIT
    set +e
    if [[ "${CLEANUP_DONE}" == "true" ]]; then
        exit "${rc}"
    fi
    CLEANUP_DONE=true

    if [[ -n "${PULL_POLL_PID}" ]] && kill -0 "${PULL_POLL_PID}" 2>/dev/null; then
        kill "${PULL_POLL_PID}" 2>/dev/null || true
        wait "${PULL_POLL_PID}" 2>/dev/null || true
    fi
    PULL_POLL_PID=""

    if [[ "${KEEP_PROCESSES}" == "true" ]]; then
        KEEP_REMOTE=true
        for ((index = 0; index < ${#PROCESS_PIDS[@]}; index++)); do
            log_warn "process retained: role=${PROCESS_ROLES[index]} pid=${PROCESS_PIDS[index]} log=${PROCESS_LOGS[index]}"
        done
        if [[ -n "${OWNED_AGENT}${OWNED_MCP}" ]]; then
            log_warn "remote services retained in ${NAMESPACE}: ${OWNED_AGENT} ${OWNED_MCP}"
        fi
        log_warn "stop retained processes and clean resources with: ./cleanup.sh --run-id ${RUN_ID}-${MONITORING_MODE}"
    else
        if ! stop_all_processes; then
            cleanup_failed=true
        elif [[ "${KEEP_REMOTE}" != "true" ]]; then
            if ! cleanup_remote_resources; then
                cleanup_failed=true
            fi
        elif [[ -n "${OWNED_AGENT}${OWNED_MCP}" ]]; then
            log_warn "remote services retained in ${NAMESPACE}: ${OWNED_AGENT} ${OWNED_MCP}"
        fi
        archive_run || cleanup_failed=true
    fi

    if [[ "${rc}" -eq 0 && "${cleanup_failed}" == "true" ]]; then
        rc=1
    fi
    if [[ "${rc}" -eq 0 ]]; then
        log_ok "monitoring verification passed"
    else
        log_err "monitoring verification failed (exit ${rc})"
    fi
    exit "${rc}"
}

common_usage() {
    cat <<'EOF'
Common options:
  --polaris-server HOST       Polaris host or IP without a port
  --polaris-grpc-port PORT    Discovery gRPC port (default 8091)
  --polaris-http-port PORT    Console HTTP port (default 8090)
  --namespace NAME            Polaris namespace
  --run-id ID                 Run ID used in service names and logs
  --agent-service NAME        Agent service name
  --mcp-service NAME          MCP service name
  --host IP                   Provider listen and advertise host (default: local IP that reaches Polaris)
  --timeout DURATION          Discovery and call timeout
  --metrics-port PORT         Pull metrics port
  --metrics-interval DURATION Metrics collection interval
  --pushgateway-address URL   Pushgateway origin for push mode
  --scenario NAME             success or mixed (default success)
  --verify-timeout DURATION   Registration and metric verification timeout
  --log-dir DIR               Log directory
  --bin-dir DIR               Directory containing packaged binaries
  --keep-remote               Keep the services created by this run
  --keep-processes            Keep processes running and retain their services
  --trigger-addr HOST:PORT    Loopback POST /trigger address for the caller
                              (default with --keep-processes: 127.0.0.1:18080)
  --debug                     Enable provider debug logs

Tokens are optional because Polaris authentication is disabled by default.
When authentication is enabled, set POLARIS_TOKEN, POLARIS_SERVICE_TOKEN,
POLARIS_CONSOLE_TOKEN, and optionally PUSHGATEWAY_TOKEN. Tokens are never
accepted as command-line arguments or written to state files.
EOF
}
