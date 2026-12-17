#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SERVER="${POLARIS_SERVER:-}"
TOTAL_TIMEOUT="${POLARIS_E2E_TOTAL_TIMEOUT:-20m}"
RUN_ID="${POLARIS_E2E_RUN_ID:-}"
LOG_DIR="${POLARIS_E2E_LOG_DIR:-${ROOT_DIR}/integration/.logs}"
BIN_DIR="${POLARIS_E2E_BIN_DIR:-}"
VERBOSE=false

usage() {
    cat <<'EOF'
Usage:
  POLARIS_SERVER=host bash integration/verify_all.sh [options]

Options:
  --server=host       Polaris host
  --namespace=name    Test namespace (default: go-agent-naming-e2e)
  --run-id=id         Run identifier
  --timeout=30s       Per-operation timeout
  --bin-dir=DIR       Prebuilt integration binaries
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
            export POLARIS_E2E_NAMESPACE="${arg#*=}"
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

if [[ -z "${RUN_ID}" ]]; then
    RUN_ID="$(date '+%Y%m%d-%H%M%S')-$$"
fi
if [[ ! "${RUN_ID}" =~ ^[A-Za-z0-9._-]+$ ]]; then
    printf 'invalid run ID: %s\n' "${RUN_ID}" >&2
    exit 2
fi

export POLARIS_SERVER="${SERVER}"
export POLARIS_E2E_RUN_ID="${RUN_ID}"
mkdir -p "${LOG_DIR}"
LOG_DIR="$(cd "${LOG_DIR}" && pwd)"
LOG_FILE="${LOG_DIR}/${RUN_ID}.log"
RUN_DIR="${LOG_DIR}/${RUN_ID}"
mkdir -p "${RUN_DIR}"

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
export POLARIS_E2E_BIN_DIR="${BIN_DIR}"
export POLARIS_E2E_AGENTCARD_PROVIDER_BIN="${BIN_DIR}/agentcard-provider"
export POLARIS_E2E_AGENTCARD_CLIENT_BIN="${BIN_DIR}/agentcard-client"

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
    (
        cd "${work_dir}" &&
            POLARIS_E2E_PROCESS_ROOT="${process_root}" \
                POLARIS_E2E_CASE_ROOT="${work_dir}" \
                "${binary}" "${test_args[@]}" -test.run "${run_pattern}"
    ) 2>&1 | tee "${case_log}"
    return "${PIPESTATUS[0]}"
}

set +e
test_args=(-test.count=1 "-test.timeout=${TOTAL_TIMEOUT}")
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
    exit "${status}"
} 2>&1 | tee "${LOG_FILE}"
status="${PIPESTATUS[0]}"
set -e

printf '[verify] log: %s\n' "${LOG_FILE}" >&2
exit "${status}"
