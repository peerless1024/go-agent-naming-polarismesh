#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${SCRIPT_DIR}/lib.sh"
SERVER="${POLARIS_SERVER:-}"
NAMESPACE="${POLARIS_E2E_NAMESPACE:-go-agent-naming-e2e}"
TOTAL_TIMEOUT="${POLARIS_E2E_TOTAL_TIMEOUT:-20m}"
RUN_ID="${POLARIS_E2E_RUN_ID:-}"
LOG_DIR="${POLARIS_E2E_LOG_DIR:-${CLOUD_DIR}/.logs}"
BIN_DIR="${POLARIS_E2E_BIN_DIR:-}"
VERBOSE=false
MONITORING_MODE="${POLARIS_MONITORING_MODE:-push}"
MONITORING_SCENARIO="${POLARIS_MONITORING_SCENARIO:-success}"
PUSHGATEWAY_ADDRESS="${POLARIS_PUSHGATEWAY_ADDRESS:-}"
RETAIN=false
PREPARE_FIXTURES=true
FIXTURE_TIMEOUT="${POLARIS_E2E_FIXTURE_TIMEOUT:-60}"

usage() {
    cat <<'EOF'
Usage:
  POLARIS_SERVER=host bash integration/cloud/run-e2e.sh [options]

Options:
  --server=host       Polaris host
  --namespace=name    Test namespace (default: go-agent-naming-e2e)
  --run-id=id         Optional run identifier; generated automatically when omitted
  --timeout=30s       Per-operation timeout
  --bin-dir=DIR       Prebuilt integration binaries
  --prepare-fixtures  Prepare or reuse one shared Skill fixture (default)
  --no-prepare-fixtures
                      Use pre-set POLARIS_SKILL_NAME and POLARIS_SKILL_VERSION
  --fixture-timeout=S Fixture visibility timeout in seconds (default: 60)
  --retain            Keep every test and monitoring process plus remote
                      services, shared Skill fixture and monitoring resources
                      until cleanup
  --monitoring-mode=MODE
                      Monitoring check: push (default), pull, or none
  --monitoring-scenario=S
                      Monitoring scenario: success (default) or mixed
  --pushgateway-address=URL
                      Pushgateway origin for push monitoring
                      (default: POLARIS_PUSHGATEWAY_ADDRESS or http://<server>:9091)
  -v                  Verbose test output
  -h, --help          Show this help
EOF
}

for arg in "$@"; do
    case "${arg}" in
        --server=*)
            SERVER="${arg#*=}"
            ;;
        --namespace=*)
            NAMESPACE="${arg#*=}"
            export POLARIS_E2E_NAMESPACE="${NAMESPACE}"
            ;;
        --run-id=*)
            RUN_ID="${arg#*=}"
            export POLARIS_E2E_RUN_ID="${RUN_ID}"
            ;;
        --timeout=*)
            export POLARIS_E2E_TIMEOUT="${arg#*=}"
            ;;
        --bin-dir=*)
            BIN_DIR="${arg#*=}"
            ;;
        --prepare-fixtures)
            PREPARE_FIXTURES=true
            ;;
        --no-prepare-fixtures)
            PREPARE_FIXTURES=false
            ;;
        --fixture-timeout=*)
            FIXTURE_TIMEOUT="${arg#*=}"
            ;;
        --monitoring-mode=*)
            MONITORING_MODE="${arg#*=}"
            ;;
        --monitoring-scenario=*)
            MONITORING_SCENARIO="${arg#*=}"
            ;;
        --pushgateway-address=*)
            PUSHGATEWAY_ADDRESS="${arg#*=}"
            ;;
        --retain)
            RETAIN=true
            ;;
        -v|--verbose)
            VERBOSE=true
            ;;
        -h|--help)
            usage
            exit 0
            ;;
        *)
            printf 'unknown option: %s\n' "${arg}" >&2
            usage >&2
            exit 2
            ;;
    esac
done

if [[ -z "${SERVER}" ]]; then
    printf 'POLARIS_SERVER or --server is required\n' >&2
    exit 2
fi
case "${MONITORING_MODE}" in
    push|pull|none) ;;
    *)
        printf 'invalid monitoring mode: %s (use push, pull, or none)\n' \
            "${MONITORING_MODE}" >&2
        exit 2
        ;;
esac
if [[ "${MONITORING_MODE}" != "none" ]]; then
    case "${MONITORING_SCENARIO}" in
        success|mixed) ;;
        *)
            printf 'invalid monitoring scenario: %s (use success or mixed)\n' \
                "${MONITORING_SCENARIO}" >&2
            exit 2
            ;;
    esac
fi
if [[ "${MONITORING_MODE}" == "push" && -z "${PUSHGATEWAY_ADDRESS}" ]]; then
    PUSHGATEWAY_ADDRESS="http://${SERVER}:9091"
fi
if [[ "${MONITORING_MODE}" == "push" &&
    "${PUSHGATEWAY_ADDRESS}" != http://* &&
    "${PUSHGATEWAY_ADDRESS}" != https://* ]]; then
    printf 'pushgateway address must start with http:// or https://: %s\n' \
        "${PUSHGATEWAY_ADDRESS}" >&2
    exit 2
fi

if [[ -z "${RUN_ID}" ]]; then
    RUN_ID="$(date '+%Y%m%d-%H%M%S')-$$"
fi
if [[ ! "${RUN_ID}" =~ ^[A-Za-z0-9._-]+$ ]]; then
    printf 'invalid run ID: %s\n' "${RUN_ID}" >&2
    exit 2
fi
if [[ ! "${FIXTURE_TIMEOUT}" =~ ^[1-9][0-9]*$ ]]; then
    printf 'invalid fixture timeout: %s\n' "${FIXTURE_TIMEOUT}" >&2
    exit 2
fi
if [[ "${PREPARE_FIXTURES}" != "true" ]]; then
    if [[ -z "${POLARIS_SKILL_NAME:-}" || -z "${POLARIS_SKILL_VERSION:-}" ]]; then
        printf '%s\n' \
            '--no-prepare-fixtures requires POLARIS_SKILL_NAME and POLARIS_SKILL_VERSION' >&2
        exit 2
    fi
fi

export POLARIS_SERVER="${SERVER}"
export POLARIS_E2E_NAMESPACE="${NAMESPACE}"
export POLARIS_E2E_RUN_ID="${RUN_ID}"
mkdir -p "${LOG_DIR}"
LOG_DIR="$(cd "${LOG_DIR}" && pwd)"
LOG_FILE="${LOG_DIR}/${RUN_ID}.log"
RUN_DIR="${LOG_DIR}/${RUN_ID}"
mkdir -p "${RUN_DIR}"
if [[ "${RETAIN}" == "true" ]]; then
    RETAINED_ROOT="${POLARIS_E2E_RETAINED_DIR:-${CLOUD_DIR}/.retained}"
    RETAINED_DIR="${RETAINED_ROOT}/${RUN_ID}"
    MANIFEST="${RETAINED_DIR}/manifest.tsv"
    mkdir -p "${RETAINED_DIR}"
    chmod 700 "${RETAINED_DIR}"
    if [[ ! -f "${MANIFEST}" ]]; then
        printf 'label\tpid\tlog\ttest\tstart\tcommand\n' > "${MANIFEST}"
    fi
fi
FIXTURES_STATE="${RUN_DIR}/fixtures.json"
FIXTURES_ENV="${RUN_DIR}/fixtures.env"

cd "${ROOT_DIR}"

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
    printf 'binary package target is %s, cloud host is %s\n' \
        "${package_target}" "${host_target}" >&2
    exit 2
fi
[[ -n "${BIN_DIR}" ]] ||
    BIN_DIR="${ROOT_DIR}/integration/bin/${host_os}-${host_arch}"

[[ "${BIN_DIR}" == /* ]] || BIN_DIR="${ROOT_DIR}/${BIN_DIR}"
[[ -d "${BIN_DIR}" ]] || {
    printf 'binary directory not found: %s; run make -C integration build\n' \
        "${BIN_DIR}" >&2
    exit 2
}
for binary in a2a.test a2a-auto-discovery.test mcp.test skill.test \
    a2a-agentcard.test a2a-v0.test monitoring.test harness.test agentcard-provider agentcard-client; do
    [[ -x "${BIN_DIR}/${binary}" ]] || {
        printf 'binary not found or not executable: %s\n' "${BIN_DIR}/${binary}" >&2
        exit 2
    }
done
if [[ "${MONITORING_MODE}" != "none" ]]; then
    for binary in agent-provider mcp-server monitoring-caller; do
        [[ -x "${BIN_DIR}/${binary}" ]] || {
            printf 'binary not found or not executable: %s\n' "${BIN_DIR}/${binary}" >&2
            exit 2
        }
    done
    if [[ "${MONITORING_SCENARIO}" == "mixed" ]]; then
        for binary in scenario-endpoints scenario-caller; do
            [[ -x "${BIN_DIR}/${binary}" ]] || {
                printf 'binary not found or not executable: %s\n' "${BIN_DIR}/${binary}" >&2
                exit 2
            }
        done
    fi
    if [[ "${MONITORING_MODE}" == "push" ]]; then
        [[ -x "${BIN_DIR}/push-relay" ]] || {
            printf 'binary not found or not executable: %s\n' "${BIN_DIR}/push-relay" >&2
            exit 2
        }
    fi
fi
export POLARIS_E2E_BIN_DIR="${BIN_DIR}"
export POLARIS_E2E_AGENTCARD_PROVIDER_BIN="${BIN_DIR}/agentcard-provider"
export POLARIS_E2E_AGENTCARD_CLIENT_BIN="${BIN_DIR}/agentcard-client"

print_log_file() {
    local file="$1"
    if [[ -s "${file}" ]]; then
        while IFS= read -r line; do
            printf '%s\n' "${line}"
        done < "${file}"
    fi
}

cleanup_fixtures() {
    if [[ "${PREPARE_FIXTURES}" != "true" || ! -f "${FIXTURES_STATE}" ]]; then
        return 0
    fi
    if [[ "${RETAIN}" == "true" ]]; then
        printf '[verify] retaining shared fixture state: %s\n' "${FIXTURES_STATE}" >&2
        return 0
    fi
    local log="${RUN_DIR}/fixtures-cleanup.log"
    local code=0
    "${CLOUD_DIR}/fixtures.sh" cleanup --state "${FIXTURES_STATE}" > "${log}" 2>&1 || code=$?
    print_log_file "${log}"
    if ((code != 0)); then
        printf '[verify] WARNING: shared fixture cleanup failed with exit %d: %s\n' \
            "${code}" "${log}" >&2
    fi
    return "${code}"
}

prepare_fixtures() {
    if [[ "${PREPARE_FIXTURES}" != "true" ]]; then
        printf '[verify] using external shared Skill %s@%s\n' \
            "${POLARIS_SKILL_NAME}" "${POLARIS_SKILL_VERSION}"
        return 0
    fi
    local log="${RUN_DIR}/fixtures-prepare.log"
    local code=0
    "${CLOUD_DIR}/fixtures.sh" prepare \
        --server "${SERVER}" \
        --namespace "${NAMESPACE}" \
        --state "${FIXTURES_STATE}" \
        --env-file "${FIXTURES_ENV}" \
        --run-id "${RUN_ID}" \
        --console-port "${POLARIS_HTTP_PORT:-8090}" \
        --skill-port "${POLARIS_SKILL_GRPC_PORT:-8094}" \
        --timeout "${FIXTURE_TIMEOUT}" > "${log}" 2>&1 || code=$?
    print_log_file "${log}"
    if ((code != 0)); then
        printf '[verify] shared fixture preparation failed with exit %d: %s\n' \
            "${code}" "${log}" >&2
        return "${code}"
    fi
    while IFS='=' read -r key value; do
        case "${key}" in
            POLARIS_SKILL_NAME|POLARIS_SKILL_VERSION|POLARIS_SKILL_MARKER)
                if [[ -n "${value}" ]]; then
                    export "${key}=${value}"
                fi
                ;;
        esac
    done < "${FIXTURES_ENV}"
    printf '[verify] shared fixture ready: skill=%s@%s\n' \
        "${POLARIS_SKILL_NAME}" "${POLARIS_SKILL_VERSION}"
}

trap cleanup_fixtures EXIT
prepare_fixtures

case_specs() {
    local suite="$1"
    local test_name="$2"
    case "${suite}:${test_name}" in
        a2a:TestA2AAutoDiscoverySearchInvalidationAndInvocation)
            # The SDK-backed binary below owns this case. Keep the raw gRPC
            # catalog variant out of aggregate verification.
            ;;
        a2a-auto-discovery:TestA2AAutoDiscoverySearchInvalidationAndInvocation)
            printf '%s\t%s\n' "${test_name}" "^${test_name}$"
            ;;
        a2a-auto-discovery:*)
            # The tagged binary contains the original A2A case as well. Run it
            # only from a2a.test so the case is not duplicated.
            ;;
        a2a-agentcard:TestPrebuiltAgentCardExamples)
            printf '%s\t%s\n' \
                'TestPrebuiltAgentCardExamples-provider' \
                '^TestPrebuiltAgentCardExamples$/^provider$'
            printf '%s\t%s\n' \
                'TestPrebuiltAgentCardExamples-client' \
                '^TestPrebuiltAgentCardExamples$/^client$'
            ;;
        a2a-agentcard:TestAgentCardMultiProtocolProvider)
            printf '%s\t%s\n' \
                'TestAgentCardMultiProtocolProvider-schema-10' \
                '^TestAgentCardMultiProtocolProvider$/^schema-10$'
            printf '%s\t%s\n' \
                'TestAgentCardMultiProtocolProvider-schema-03' \
                '^TestAgentCardMultiProtocolProvider$/^schema-03$'
            printf '%s\t%s\n' \
                'TestAgentCardMultiProtocolProvider-no-serve' \
                '^TestAgentCardMultiProtocolProvider$/^no-serve$'
            ;;
        *)
            printf '%s\t%s\n' "${test_name}" "^${test_name}$"
            ;;
    esac
}

run_case() {
    local suite="$1"
    local binary="$2"
    local case_id="$3"
    local run_pattern="$4"
    local work_dir="${RUN_DIR}/${suite}/${case_id}"
    local process_root="${work_dir}/processes"
    local case_log="${work_dir}/log/${case_id}.log"
    mkdir -p "${work_dir}/log" "${process_root}"
    printf '[verify] suite=%s case=%s workdir=%s log=%s run=%s\n' \
        "${suite}" "${case_id}" "${work_dir}" "${case_log}" "${run_pattern}"
    if [[ "${RETAIN}" == "true" ]]; then
        local ready_file="${work_dir}/keep.ready"
        rm -f "${ready_file}"
        local quoted_args=""
        local arg
        for arg in "${test_args[@]}" -test.run "${run_pattern}"; do
            quoted_args="${quoted_args} $(printf '%q' "${arg}")"
        done
        local command
        command="export POLARIS_E2E_KEEP=1; export POLARIS_E2E_KEEP_READY_FILE=$(printf '%q' "${ready_file}"); export POLARIS_E2E_PROCESS_ROOT=$(printf '%q' "${process_root}"); export POLARIS_E2E_CASE_ROOT=$(printf '%q' "${work_dir}"); cd $(printf '%q' "${work_dir}") || exit 1; $(printf '%q' "${binary}")${quoted_args} > $(printf '%q' "${case_log}") 2>&1 & child=\$!; trap 'kill -TERM \$child 2>/dev/null; wait \$child; exit 0' TERM INT HUP; wait \$child; exit 0"
        nohup bash -lc "${command}" </dev/null >/dev/null 2>&1 &
        local pid=$!
        local start command_line
        start="$(ps -p "${pid}" -o lstart= 2>/dev/null | xargs || true)"
        command_line="$(ps -p "${pid}" -o command= 2>/dev/null | xargs || true)"
        if [[ -n "${start}" && -n "${command_line}" ]]; then
            printf '%s\t%s\t%s\t%s\t%s\t%s\n' \
                "verify.${RUN_ID}.${suite}.${case_id}" "${pid}" "${case_log}" \
                "${suite}/${case_id}" "${start}" "${command_line}" >> "${MANIFEST}"
        fi
        wait_for_retained_case "${suite}/${case_id}" "${pid}" "${case_log}" "${ready_file}"
        return $?
    fi
    (
        cd "${work_dir}" &&
            POLARIS_E2E_PROCESS_ROOT="${process_root}" \
                POLARIS_E2E_CASE_ROOT="${work_dir}" \
                "${binary}" "${test_args[@]}" -test.run "${run_pattern}"
    ) 2>&1 | tee "${case_log}"
    return "${PIPESTATUS[0]}"
}

wait_for_retained_case() {
    local label="$1"
    local pid="$2"
    local log="$3"
    local ready="$4"
    local wait_seconds="${POLARIS_E2E_RETAIN_WAIT_SECONDS:-1800}"
    [[ "${wait_seconds}" =~ ^[0-9]+$ ]] || wait_seconds=1800
    local deadline=$((SECONDS + wait_seconds))
    while ((SECONDS < deadline)); do
        if [[ -f "${ready}" ]] && kill -0 "${pid}" 2>/dev/null; then
            printf '[verify] PASS %s (retained pid=%s)\n' "${label}" "${pid}"
            return 0
        fi
        local process_state
        process_state="$(ps -p "${pid}" -o stat= 2>/dev/null | tr -d '[:space:]' || true)"
        if [[ -z "${process_state}" || "${process_state}" == Z* ]]; then
            local rc=0
            wait "${pid}" || rc=$?
            if [[ -f "${ready}" ]]; then
                printf '[verify] PASS %s\n' "${label}"
                return 0
            fi
            if ((rc == 0)); then
                printf '[verify] PASS %s (finished without a long-lived process)\n' "${label}"
                return 0
            fi
            printf '[verify] FAIL %s (exit=%d)\n' "${label}" "${rc}" >&2
            tail -60 "${log}" >&2 || true
            return "${rc}"
        fi
        sleep 0.25
    done
    printf '[verify] FAIL %s timed out waiting for the retained case\n' "${label}" >&2
    kill -TERM "${pid}" 2>/dev/null || true
    tail -60 "${log}" >&2 || true
    return 1
}

set +e
test_args=(-test.count=1)
if [[ "${RETAIN}" == "true" ]]; then
    test_args+=(-test.timeout=0)
else
    test_args+=("-test.timeout=${TOTAL_TIMEOUT}")
fi
if [[ "${VERBOSE}" == "true" ]]; then
    test_args+=(-test.v)
fi
{
    status=0
    sdk_discovery_ran=false
    for binary in a2a.test a2a-auto-discovery.test mcp.test skill.test \
        a2a-agentcard.test a2a-v0.test monitoring.test harness.test; do
        suite="${binary%.test}"
        list_dir="${RUN_DIR}/${suite}/_list"
        mkdir -p "${list_dir}"
        if ! list_output="$(
            cd "${list_dir}" && "${BIN_DIR}/${binary}" -test.list '^Test'
        )"; then
            printf '[verify] FAIL suite=%s cannot list tests\n' "${suite}" >&2
            status=1
            continue
        fi
        found_test=false
        while IFS= read -r test_name; do
            [[ "${test_name}" == Test* ]] || continue
            found_test=true
            while IFS=$'\t' read -r case_id run_pattern; do
                [[ -n "${case_id}" ]] || continue
                if [[ "${suite}" == "a2a-auto-discovery" &&
                    "${case_id}" == "TestA2AAutoDiscoverySearchInvalidationAndInvocation" ]]; then
                    sdk_discovery_ran=true
                fi
                run_case "${suite}" "${BIN_DIR}/${binary}" "${case_id}" "${run_pattern}" || status=1
            done < <(case_specs "${suite}" "${test_name}")
        done <<< "${list_output}"
        if [[ "${found_test}" != "true" ]]; then
            printf '[verify] FAIL suite=%s has no tests\n' "${suite}" >&2
            status=1
        fi
    done
    if [[ "${sdk_discovery_ran}" != "true" ]]; then
        printf '[verify] FAIL suite=a2a-auto-discovery SDK-backed discovery case was not run\n' >&2
        status=1
    fi
    if [[ "${MONITORING_MODE}" != "none" ]]; then
        monitoring_script="${ROOT_DIR}/integration/monitoring/run-cloud-push.sh"
        if [[ "${MONITORING_MODE}" == "pull" ]]; then
            monitoring_script="${ROOT_DIR}/integration/monitoring/run-local-pull.sh"
        fi
        if [[ ! -x "${monitoring_script}" ]]; then
            printf '[verify] FAIL monitoring script not found: %s\n' \
                "${monitoring_script}" >&2
            status=1
        else
            printf '[verify] monitoring mode=%s scenario=%s\n' \
                "${MONITORING_MODE}" "${MONITORING_SCENARIO}"
            monitoring_args=(
                --polaris-server "${SERVER}"
                --polaris-grpc-port "${POLARIS_GRPC_PORT:-8091}"
                --polaris-http-port "${POLARIS_HTTP_PORT:-8090}"
                --namespace "${NAMESPACE}"
                --run-id "${RUN_ID}"
                --scenario "${MONITORING_SCENARIO}"
                --bin-dir "${BIN_DIR}"
                --log-dir "${LOG_DIR}"
            )
            if [[ "${MONITORING_MODE}" == "push" ]]; then
                monitoring_args+=(--pushgateway-address "${PUSHGATEWAY_ADDRESS}")
            fi
            if [[ "${RETAIN}" == "true" ]]; then
                monitoring_args+=(--keep-processes)
            fi
            "${monitoring_script}" "${monitoring_args[@]}" || status=1
        fi
    fi
    exit "${status}"
} 2>&1 | tee "${LOG_FILE}"
status="${PIPESTATUS[0]}"
set -e

cleanup_status=0
cleanup_fixtures || cleanup_status=$?
trap - EXIT
if ((status == 0 && cleanup_status != 0)); then
    status="${cleanup_status}"
fi

printf '[verify] run_id: %s\n' "${RUN_ID}" >&2
printf '[verify] log: %s\n' "${LOG_FILE}" >&2
if [[ "${RETAIN}" == "true" ]]; then
    printf '[verify] retained manifest: %s\n' "${MANIFEST}" >&2
    printf '[verify] cleanup: bash integration/cloud/cleanup.sh --run-id %q --delete-services --force --polaris-server %q --polaris-http-port %q --namespace %q\n' \
        "${RUN_ID}" "${SERVER}" "${POLARIS_HTTP_PORT:-8090}" "${NAMESPACE}" >&2
fi
exit "${status}"
