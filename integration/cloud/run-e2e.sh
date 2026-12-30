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
CREATE_ARCHIVE=true
ARCHIVE_DIR="${POLARIS_E2E_ARCHIVE_DIR:-${CLOUD_DIR}/dist}"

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
  --no-archive        Do not create the log archive automatically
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
        --no-archive)
            CREATE_ARCHIVE=false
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
PACKAGE_NAME="$(basename "${ROOT_DIR}")"
STARTED_AT="$(date -u '+%Y-%m-%dT%H:%M:%SZ')"
ANALYSIS_FILE="${RUN_DIR}/analysis.txt"
SUMMARY_FILE="${RUN_DIR}/summary.json"
MANIFEST_JSON="${RUN_DIR}/manifest.json"
FIXTURES_PREPARED=false
FIXTURES_RETAINED=false
FIXTURES_EXTERNAL=false
FIXTURES_CLEANUP_EXIT_CODE=""
RUN_ERROR=""
rm -f "${ANALYSIS_FILE}" "${SUMMARY_FILE}" "${MANIFEST_JSON}" \
    "${RUN_DIR}/monitoring/summary.json" "${RUN_DIR}/monitoring/result.json"
find "${RUN_DIR}" -type f -name result.json -delete 2>/dev/null || true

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

utc_now() {
    date -u '+%Y-%m-%dT%H:%M:%SZ'
}

write_json_atomic() {
    local path="$1"
    local content="$2"
    local temporary="${path}.tmp.$$"
    mkdir -p "$(dirname "${path}")"
    printf '%s\n' "${content}" > "${temporary}"
    mv -f "${temporary}" "${path}"
}

write_manifest() {
    local finished_at="${1:-}"
    local exit_code="${2:-}"
    local retain_json="false"
    local prepared_json="false"
    local external_json="false"
    local retained_json="false"
    local retained_manifest=""
    local cleanup_command=""
    if [[ "${RETAIN}" == "true" ]]; then
        retain_json="true"
        retained_manifest="${MANIFEST}"
        cleanup_command="$(printf 'bash integration/cloud/cleanup.sh --run-id %q --delete-services --force --polaris-server %q --polaris-http-port %q --namespace %q' \
            "${RUN_ID}" "${SERVER}" "${POLARIS_HTTP_PORT:-8090}" "${NAMESPACE}")"
    fi
    if [[ "${FIXTURES_PREPARED}" == "true" ]]; then
        prepared_json="true"
    fi
    if [[ "${FIXTURES_EXTERNAL}" == "true" ]]; then
        external_json="true"
    fi
    if [[ "${FIXTURES_RETAINED}" == "true" ]]; then
        retained_json="true"
    fi
    local manifest_json
    manifest_json="$(jq -n \
        --arg run_id "${RUN_ID}" \
        --arg package "${PACKAGE_NAME}" \
        --arg server "${SERVER}" \
        --arg grpc_port "${POLARIS_GRPC_PORT:-8091}" \
        --arg http_port "${POLARIS_HTTP_PORT:-8090}" \
        --arg namespace "${NAMESPACE}" \
        --arg started_at "${STARTED_AT}" \
        --arg finished_at "${finished_at}" \
        --arg exit_code "${exit_code}" \
        --argjson retain "${retain_json}" \
        --arg monitoring_mode "${MONITORING_MODE}" \
        --arg monitoring_scenario "${MONITORING_SCENARIO}" \
        --arg bin_dir "${BIN_DIR}" \
        --arg run_dir "${RUN_DIR}" \
        --arg log_file "${LOG_FILE}" \
        --arg analysis_file "${ANALYSIS_FILE}" \
        --arg summary_file "${SUMMARY_FILE}" \
        --arg package_target "${package_target}" \
        --argjson fixtures_prepared "${prepared_json}" \
        --argjson fixtures_external "${external_json}" \
        --argjson fixtures_retained "${retained_json}" \
        --arg fixtures_cleanup_exit_code "${FIXTURES_CLEANUP_EXIT_CODE}" \
        --arg retained_manifest "${retained_manifest}" \
        --arg cleanup_command "${cleanup_command}" \
        --arg run_error "${RUN_ERROR}" '
        {
            run_id: $run_id,
            package: $package,
            server: $server,
            grpc_port: $grpc_port,
            http_port: $http_port,
            namespace: $namespace,
            selected_cases: "all",
            started_at: $started_at,
            finished_at: (if $finished_at == "" then null else $finished_at end),
            exit_code: (if $exit_code == "" then null else ($exit_code | tonumber) end),
            retain: $retain,
            monitoring_mode: $monitoring_mode,
            monitoring_scenario: $monitoring_scenario,
            bin_dir: $bin_dir,
            run_dir: $run_dir,
            log_file: $log_file,
            analysis_file: $analysis_file,
            summary_file: $summary_file,
            package_target: (if $package_target == "" then null else $package_target end),
            fixtures: {
                prepared: $fixtures_prepared,
                external: $fixtures_external,
                retained: $fixtures_retained,
                cleanup_exit_code: (
                    if $fixtures_cleanup_exit_code == "" then null
                    else ($fixtures_cleanup_exit_code | tonumber)
                    end
                )
            },
            retained_manifest: (
                if $retained_manifest == "" then null else $retained_manifest end
            ),
            cleanup_command: (
                if $cleanup_command == "" then null else $cleanup_command end
            ),
            error: (if $run_error == "" then null else $run_error end)
        }')"
    write_json_atomic "${MANIFEST_JSON}" "${manifest_json}"
}

write_case_result() {
    local suite="$1"
    local case_id="$2"
    local run_pattern="$3"
    local case_status="$4"
    local case_code="$5"
    local case_retained="$6"
    local case_pid="$7"
    local case_started_at="$8"
    local case_finished_at="$9"
    local start_epoch="${10}"
    local finish_epoch="${11}"
    local log_rel="${12}"
    local error_msg="${13:-}"
    local duration_seconds=$((finish_epoch - start_epoch))
    if ((duration_seconds < 0)); then
        duration_seconds=0
    fi
    local result_path="${RUN_DIR}/${suite}/${case_id}/result.json"
    local result_json
    result_json="$(jq -n \
        --arg scenario "${suite}/${case_id}" \
        --arg suite "${suite}" \
        --arg case_id "${case_id}" \
        --arg run "${run_pattern}" \
        --arg case_status "${case_status}" \
        --argjson case_code "${case_code}" \
        --argjson case_retained "${case_retained}" \
        --arg case_pid "${case_pid}" \
        --arg started_at "${case_started_at}" \
        --arg finished_at "${case_finished_at}" \
        --argjson duration_seconds "${duration_seconds}" \
        --arg log_rel "${log_rel}" \
        --arg result_rel "${suite}/${case_id}/result.json" \
        --arg error_msg "${error_msg}" '
        {
            scenario: $scenario,
            suite: $suite,
            case: $case_id,
            run: $run,
            status: $case_status,
            code: $case_code,
            retained: $case_retained,
            pid: (if $case_pid == "" then null else ($case_pid | tonumber) end),
            started_at: $started_at,
            finished_at: $finished_at,
            duration_seconds: $duration_seconds,
            log: (if $log_rel == "" then null else $log_rel end),
            path: $result_rel,
            error: (if $error_msg == "" then null else $error_msg end)
        }')"
    write_json_atomic "${result_path}" "${result_json}"
}

write_synthetic_failure() {
    local suite="$1"
    local case_id="$2"
    local run_pattern="$3"
    local log_rel="$4"
    local message="$5"
    mkdir -p "$(dirname "${RUN_DIR}/${log_rel}")"
    printf '%s\n' "${message}" > "${RUN_DIR}/${log_rel}"
    local now epoch
    now="$(utc_now)"
    epoch="$(date +%s)"
    write_case_result "${suite}" "${case_id}" "${run_pattern}" failed 1 false "" \
        "${now}" "${now}" "${epoch}" "${epoch}" "${log_rel}" "${message}"
}

write_monitoring_report() {
    local mode="$1"
    local scenario_name="$2"
    local monitoring_code="$3"
    local monitoring_started_at="$4"
    local monitoring_finished_at="$5"
    local start_epoch="$6"
    local finish_epoch="$7"
    local error_msg="${8:-}"
    local monitoring_status="passed"
    local metrics_verified="true"
    local duration_seconds=$((finish_epoch - start_epoch))
    if ((duration_seconds < 0)); then
        duration_seconds=0
    fi
    if ((monitoring_code != 0)); then
        monitoring_status="failed"
        metrics_verified="false"
        if [[ -z "${error_msg}" ]]; then
            error_msg="monitoring verification failed with exit ${monitoring_code}"
        fi
    fi
    local monitoring_run_dir="${LOG_DIR}/${RUN_ID}-${mode}"
    local metrics series samples
    metrics="$(cloud_count_monitoring_metrics "${mode}" "${monitoring_run_dir}")"
    series="${metrics%%$'\t'*}"
    samples="${metrics#*$'\t'}"
    local retained_json="false"
    if [[ "${RETAIN}" == "true" ]]; then
        retained_json="true"
    fi
    local report_dir="${RUN_DIR}/monitoring"
    local result_json summary_json
    result_json="$(jq -n \
        --arg mode "${mode}" \
        --arg scenario_name "${scenario_name}" \
        --arg run_id "${RUN_ID}" \
        --arg case_status "${monitoring_status}" \
        --argjson code "${monitoring_code}" \
        --argjson retained "${retained_json}" \
        --arg started_at "${monitoring_started_at}" \
        --arg finished_at "${monitoring_finished_at}" \
        --argjson duration_seconds "${duration_seconds}" \
        --arg log_rel "../${RUN_ID}-${mode}/run.log" \
        --arg error_msg "${error_msg}" '
        {
            scenario: ("monitoring/" + $mode + "/" + $scenario_name),
            suite: "monitoring",
            case: ($mode + "-" + $scenario_name),
            run: ($run_id + "-" + $mode),
            status: $case_status,
            code: $code,
            retained: $retained,
            pid: null,
            started_at: $started_at,
            finished_at: $finished_at,
            duration_seconds: $duration_seconds,
            log: $log_rel,
            path: "monitoring/result.json",
            error: (if $error_msg == "" then null else $error_msg end)
        }')"
    summary_json="$(jq -n \
        --arg mode "${mode}" \
        --arg scenario_name "${scenario_name}" \
        --argjson metrics_verified "${metrics_verified}" \
        --argjson series "${series}" \
        --argjson samples "${samples}" \
        --argjson code "${monitoring_code}" \
        --arg run_dir "${monitoring_run_dir}" '
        {
            mode: $mode,
            scenario: $scenario_name,
            metrics_verified: $metrics_verified,
            series: $series,
            samples: $samples,
            exit_code: $code,
            run_dir: $run_dir
        }')"
    write_json_atomic "${report_dir}/result.json" "${result_json}"
    write_json_atomic "${report_dir}/summary.json" "${summary_json}"
}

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
        FIXTURES_RETAINED=true
        printf '[verify] retaining shared fixture state: %s\n' "${FIXTURES_STATE}" >&2
        return 0
    fi
    local log="${RUN_DIR}/fixtures-cleanup.log"
    local code=0
    "${CLOUD_DIR}/fixtures.sh" cleanup --state "${FIXTURES_STATE}" > "${log}" 2>&1 || code=$?
    FIXTURES_CLEANUP_EXIT_CODE="${code}"
    print_log_file "${log}"
    if ((code != 0)); then
        printf '[verify] WARNING: shared fixture cleanup failed with exit %d: %s\n' \
            "${code}" "${log}" >&2
    fi
    return "${code}"
}

prepare_fixtures() {
    if [[ "${PREPARE_FIXTURES}" != "true" ]]; then
        FIXTURES_EXTERNAL=true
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
    FIXTURES_PREPARED=true
    printf '[verify] shared fixture ready: skill=%s@%s\n' \
        "${POLARIS_SKILL_NAME}" "${POLARIS_SKILL_VERSION}"
}

write_manifest "" ""
trap cleanup_fixtures EXIT
fixture_status=0
prepare_fixtures || fixture_status=$?
if ((fixture_status != 0)); then
    RUN_ERROR="shared fixture preparation failed"
fi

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
    local log_rel="${suite}/${case_id}/log/${case_id}.log"
    local started_at finished_at start_epoch finish_epoch
    started_at="$(utc_now)"
    start_epoch="$(date +%s)"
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
        command="export POLARIS_E2E_KEEP=1; export POLARIS_E2E_KEEP_READY_FILE=$(printf '%q' "${ready_file}"); export POLARIS_E2E_PROCESS_ROOT=$(printf '%q' "${process_root}"); export POLARIS_E2E_CASE_ROOT=$(printf '%q' "${work_dir}"); cd $(printf '%q' "${work_dir}") || exit 1; $(printf '%q' "${binary}")${quoted_args} > $(printf '%q' "${case_log}") 2>&1 & child=\$!; trap 'kill -TERM \$child 2>/dev/null; wait \$child 2>/dev/null; exit 0' TERM INT HUP; status=0; wait \$child || status=\$?; exit \$status"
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
        local rc=0
        wait_for_retained_case "${suite}/${case_id}" "${pid}" "${case_log}" "${ready_file}" || rc=$?
        finished_at="$(utc_now)"
        finish_epoch="$(date +%s)"
        write_case_result "${suite}" "${case_id}" "${run_pattern}" \
            "${CASE_STATUS}" "${CASE_CODE}" "${CASE_RETAINED}" "${CASE_PID}" \
            "${started_at}" "${finished_at}" "${start_epoch}" "${finish_epoch}" \
            "${log_rel}" "${CASE_ERROR}"
        return "${rc}"
    fi
    local rc=0
    (
        cd "${work_dir}" &&
            POLARIS_E2E_PROCESS_ROOT="${process_root}" \
                POLARIS_E2E_CASE_ROOT="${work_dir}" \
                "${binary}" "${test_args[@]}" -test.run "${run_pattern}"
    ) 2>&1 | tee "${case_log}"
    rc="${PIPESTATUS[0]}"
    finished_at="$(utc_now)"
    finish_epoch="$(date +%s)"
    if ((rc == 0)); then
        write_case_result "${suite}" "${case_id}" "${run_pattern}" \
            passed 0 false "" "${started_at}" "${finished_at}" \
            "${start_epoch}" "${finish_epoch}" "${log_rel}" ""
    else
        write_case_result "${suite}" "${case_id}" "${run_pattern}" \
            failed "${rc}" false "" "${started_at}" "${finished_at}" \
            "${start_epoch}" "${finish_epoch}" "${log_rel}" \
            "case exited with status ${rc}"
    fi
    return "${rc}"
}

wait_for_retained_case() {
    local label="$1"
    local pid="$2"
    local log="$3"
    local ready="$4"
    local wait_seconds="${POLARIS_E2E_RETAIN_WAIT_SECONDS:-1800}"
    [[ "${wait_seconds}" =~ ^[0-9]+$ ]] || wait_seconds=1800
    CASE_STATUS="failed"
    CASE_CODE=1
    CASE_RETAINED="false"
    CASE_PID=""
    CASE_ERROR=""
    local deadline=$((SECONDS + wait_seconds))
    while ((SECONDS < deadline)); do
        if [[ -f "${ready}" ]] && kill -0 "${pid}" 2>/dev/null; then
            CASE_STATUS="passed"
            CASE_CODE=0
            CASE_RETAINED="true"
            CASE_PID="${pid}"
            printf '[verify] PASS %s (retained pid=%s)\n' "${label}" "${pid}"
            return 0
        fi
        local process_state
        process_state="$(ps -p "${pid}" -o stat= 2>/dev/null | tr -d '[:space:]' || true)"
        if [[ -z "${process_state}" || "${process_state}" == Z* ]]; then
            local rc=0
            wait "${pid}" || rc=$?
            if [[ -f "${ready}" ]]; then
                CASE_STATUS="passed"
                CASE_CODE=0
                printf '[verify] PASS %s\n' "${label}"
                return 0
            fi
            if ((rc == 0)); then
                CASE_STATUS="passed"
                CASE_CODE=0
                printf '[verify] PASS %s (finished without a long-lived process)\n' "${label}"
                return 0
            fi
            CASE_STATUS="failed"
            CASE_CODE="${rc}"
            CASE_ERROR="retained process exited before KEEP marker"
            printf '[verify] FAIL %s (exit=%d)\n' "${label}" "${rc}" >&2
            tail -60 "${log}" >&2 || true
            return "${rc}"
        fi
        sleep 0.25
    done
    CASE_STATUS="timed_out"
    CASE_CODE=1
    CASE_ERROR="timed out waiting for the retained case"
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
    status="${fixture_status}"
    if ((status != 0)); then
        printf '[verify] FAIL %s (exit=%d); skipping verification\n' \
            "${RUN_ERROR:-shared fixture preparation failed}" "${status}" >&2
    else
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
                write_synthetic_failure "${suite}" "_list" "-test.list" \
                    "${suite}/_list/error.log" "cannot list tests in ${binary}"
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
                write_synthetic_failure "${suite}" "_discovery" "-test.list" \
                    "${suite}/_discovery/error.log" "suite ${suite} has no tests"
                status=1
            fi
        done
        if [[ "${sdk_discovery_ran}" != "true" ]]; then
            printf '[verify] FAIL suite=a2a-auto-discovery SDK-backed discovery case was not run\n' >&2
            write_synthetic_failure "a2a-auto-discovery" \
                "TestA2AAutoDiscoverySearchInvalidationAndInvocation" \
                "^TestA2AAutoDiscoverySearchInvalidationAndInvocation$" \
                "a2a-auto-discovery/TestA2AAutoDiscoverySearchInvalidationAndInvocation/error.log" \
                "SDK-backed discovery case was not run"
            status=1
        fi
        if [[ "${MONITORING_MODE}" != "none" ]]; then
            monitoring_started_at="$(utc_now)"
            monitoring_start_epoch="$(date +%s)"
            monitoring_rc=0
            monitoring_error=""
            monitoring_script="${ROOT_DIR}/integration/monitoring/run-cloud-push.sh"
            if [[ "${MONITORING_MODE}" == "pull" ]]; then
                monitoring_script="${ROOT_DIR}/integration/monitoring/run-local-pull.sh"
            fi
            if [[ ! -x "${monitoring_script}" ]]; then
                printf '[verify] FAIL monitoring script not found: %s\n' \
                    "${monitoring_script}" >&2
                monitoring_rc=1
                monitoring_error="monitoring script not found: ${monitoring_script}"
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
                "${monitoring_script}" "${monitoring_args[@]}" || monitoring_rc=$?
                if ((monitoring_rc != 0)); then
                    status=1
                fi
            fi
            monitoring_finished_at="$(utc_now)"
            monitoring_finish_epoch="$(date +%s)"
            write_monitoring_report "${MONITORING_MODE}" "${MONITORING_SCENARIO}" \
                "${monitoring_rc}" "${monitoring_started_at}" "${monitoring_finished_at}" \
                "${monitoring_start_epoch}" "${monitoring_finish_epoch}" "${monitoring_error}"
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

FINISHED_AT="$(utc_now)"
write_manifest "${FINISHED_AT}" "${status}"

report_rc=0
"${CLOUD_DIR}/summarize-results.sh" --collect --output "${ANALYSIS_FILE}" "${RUN_DIR}" >/dev/null || report_rc=$?
if ((report_rc != 0)); then
    printf '[verify] WARNING: failed to generate result report (exit %d)\n' "${report_rc}" >&2
    status=1
    FINISHED_AT="$(utc_now)"
    write_manifest "${FINISHED_AT}" "${status}"
fi

archive_path=""
checksum_path=""
pack_output=""
if [[ "${CREATE_ARCHIVE}" == "true" ]]; then
    mkdir -p "${ARCHIVE_DIR}"
    ARCHIVE_DIR="$(cd "${ARCHIVE_DIR}" && pwd)"
    archive_path="${ARCHIVE_DIR}/go-agent-naming-logs-${RUN_ID}.tar.gz"
    pack_rc=0
    pack_output="$("${CLOUD_DIR}/pack-logs.sh" --run-id "${RUN_ID}" --output "${archive_path}" 2>&1)" || pack_rc=$?
    if ((pack_rc != 0)); then
        printf '%s\n' "${pack_output}" >&2
        printf '[verify] WARNING: failed to create log archive (exit %d)\n' "${pack_rc}" >&2
        archive_path=""
        status=1
        FINISHED_AT="$(utc_now)"
        write_manifest "${FINISHED_AT}" "${status}"
        refresh_rc=0
        "${CLOUD_DIR}/summarize-results.sh" --collect --output "${ANALYSIS_FILE}" "${RUN_DIR}" >/dev/null || refresh_rc=$?
        if ((refresh_rc != 0)); then
            printf '[verify] WARNING: failed to refresh result report (exit %d)\n' "${refresh_rc}" >&2
        fi
    else
        checksum_path="${archive_path}.sha256"
        if [[ ! -f "${checksum_path}" ]]; then
            checksum_path=""
        fi
    fi
fi

printf '\n'
if [[ -s "${ANALYSIS_FILE}" ]]; then
    print_log_file "${ANALYSIS_FILE}"
fi
printf '\n'
printf '[verify] finished: %s\n' "${FINISHED_AT}" >&2
printf '[verify] exit_code: %d\n' "${status}" >&2
printf '[verify] run_id: %s\n' "${RUN_ID}" >&2
printf '[verify] log: %s\n' "${LOG_FILE}" >&2
printf '[verify] report: %s\n' "${ANALYSIS_FILE}" >&2
printf '[verify] summary: %s\n' "${SUMMARY_FILE}" >&2
printf '[verify] manifest: %s\n' "${MANIFEST_JSON}" >&2
if [[ "${RETAIN}" == "true" ]]; then
    printf '[verify] retained manifest: %s\n' "${MANIFEST}" >&2
    printf '[verify] cleanup: bash integration/cloud/cleanup.sh --run-id %q --delete-services --force --polaris-server %q --polaris-http-port %q --namespace %q\n' \
        "${RUN_ID}" "${SERVER}" "${POLARIS_HTTP_PORT:-8090}" "${NAMESPACE}" >&2
fi
if [[ -n "${archive_path}" ]]; then
    printf '[verify] log archive: %s\n' "${archive_path}" >&2
    if [[ -n "${checksum_path}" ]]; then
        verify_tool="sha256sum"
        if ! command -v sha256sum >/dev/null 2>&1; then
            verify_tool="shasum -a 256"
        fi
        printf '[verify] checksum: %s\n' "${checksum_path}" >&2
        printf '[verify] verify: (cd %q && %s -c %q)\n' \
            "$(dirname "${archive_path}")" "${verify_tool}" "$(basename "${checksum_path}")" >&2
    fi
fi
if ((status == 0)); then
    printf '[verify] Cloud E2E passed.\n' >&2
else
    printf '[verify] Cloud E2E failed; inspect %s and logs under %s\n' \
        "${ANALYSIS_FILE}" "${LOG_DIR}" >&2
fi
exit "${status}"
