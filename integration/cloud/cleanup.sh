#!/bin/bash

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${SCRIPT_DIR}/lib.sh"
source "${ROOT_DIR}/internal/scripts/cleanup_common.sh"

cleanup_init integration
CLEANUP_NAMESPACE="${POLARIS_E2E_NAMESPACE:-go-agent-naming-e2e}"
CLEANUP_SERVICE_OWNER="trpc-agent-naming-polarismesh-e2e"
CLEANUP_SKILL_OWNER="trpc-agent-naming-polarismesh-e2e"

RETAINED_DIR="${POLARIS_E2E_RETAINED_DIR:-${CLOUD_DIR}/.retained}"
LOG_DIR="${POLARIS_E2E_LOG_DIR:-${CLOUD_DIR}/.logs}"

process_alive() {
    local pid="$1"
    local state
    kill -0 "${pid}" 2>/dev/null || return 1
    state="$(ps -p "${pid}" -o stat= 2>/dev/null | tr -d '[:space:]' || true)"
    [[ -n "${state}" && "${state}" != Z* ]]
}

stop_manifest_processes() {
    local manifest="$1"
    local manifest_run_id="$2"
    [[ -f "${manifest}" ]] || return 0
    local -a pids=()
    local label pid _log _test expected_start expected_command actual_start actual_command
    while IFS=$'\t' read -r label pid _log _test expected_start expected_command; do
        [[ "${label}" == "label" || -z "${pid}" ]] && continue
        local adopted=false
        if [[ -n "${label}" ]] && command -v launchctl >/dev/null 2>&1; then
            local launch_pid
            launch_pid="$(launchctl list 2>/dev/null | awk -v label="${label}" '$3 == label {print $1}' || true)"
            if [[ -n "${launch_pid}" && "${launch_pid}" != "-" && "${launch_pid}" != "${pid}" ]]; then
                pid="${launch_pid}"
                adopted=true
            fi
        fi
        if ! process_alive "${pid}"; then
            if [[ -n "${label}" ]] && command -v launchctl >/dev/null 2>&1; then
                launchctl remove "${label}" >/dev/null 2>&1 || true
            fi
            continue
        fi
        actual_start="$(ps -p "${pid}" -o lstart= 2>/dev/null | xargs || true)"
        actual_command="$(ps -p "${pid}" -o command= 2>/dev/null | xargs || true)"
        if [[ "${adopted}" == "true" ]]; then
            if [[ "${actual_command}" != *"${manifest_run_id}"* ]] ||
                { [[ "${actual_command}" != *"-tags=integration"* ]] &&
                    [[ "${actual_command}" != *".test"* ]]; }; then
                echo "stale adopted launchctl record ignored: pid=${pid}" >&2
                continue
            fi
        elif [[ "${actual_start}" != "${expected_start}" ||
            "${actual_command}" != "${expected_command}" ]]; then
            echo "stale retained record ignored: pid=${pid}" >&2
            continue
        fi
        if [[ -n "${label}" ]] && command -v launchctl >/dev/null 2>&1; then
            echo "removing retained launchctl job: ${label}"
            launchctl remove "${label}" >/dev/null 2>&1 || true
        fi
        if ! process_alive "${pid}"; then
            continue
        fi
        echo "stopping retained process: pid=${pid}"
        if kill -TERM "${pid}" 2>/dev/null; then
            pids+=("${pid}")
        fi
    done < "${manifest}"
    local attempt remaining
    for attempt in $(seq 1 40); do
        remaining=0
        for pid in ${pids[@]+"${pids[@]}"}; do
            if process_alive "${pid}"; then
                remaining=1
                break
            fi
        done
        if ((remaining == 0)); then
            return 0
        fi
        sleep 0.25
    done
    for pid in ${pids[@]+"${pids[@]}"}; do
        if process_alive "${pid}"; then
            echo "force-stopping retained process: pid=${pid}" >&2
            local process_table
            process_table="$(ps -ax -o pid= -o ppid= 2>/dev/null || true)"
            local -a descendants=("${pid}")
            local index=0 parent child
            while ((index < ${#descendants[@]})); do
                parent="${descendants[index]}"
                while IFS= read -r child; do
                    [[ -n "${child}" ]] && descendants+=("${child}")
                done < <(
                    awk -v parent="${parent}" '$2 == parent {print $1}' \
                        <<< "${process_table}"
                )
                index=$((index + 1))
            done
            index=$((${#descendants[@]} - 1))
            while ((index >= 0)); do
                kill -KILL "${descendants[index]}" 2>/dev/null || true
                index=$((index - 1))
            done
        fi
    done
}

stop_retained_processes() {
    local target_run_id="${1:-${RUN_ID}}"
    local status=0
    local manifest run_id
    if [[ -n "${target_run_id}" ]]; then
        for manifest in \
            "${RETAINED_DIR}/${target_run_id}/manifest.tsv" \
            "${LOG_DIR}/${target_run_id}/manifest.tsv"; do
            [[ -f "${manifest}" ]] || continue
            stop_manifest_processes "${manifest}" "${target_run_id}" || status=1
        done
        return "${status}"
    fi
    while IFS= read -r manifest; do
        [[ -n "${manifest}" ]] || continue
        run_id="$(basename "$(dirname "${manifest}")")"
        stop_manifest_processes "${manifest}" "${run_id}" || status=1
    done < <(
        find "${RETAINED_DIR}" -mindepth 2 -maxdepth 2 -type f \
            -name manifest.tsv -print 2>/dev/null | sort
    )
    return "${status}"
}

preview_manifest_processes() {
    local manifest="$1"
    [[ -f "${manifest}" ]] || return 0
    local label pid log _test _start _command
    while IFS=$'\t' read -r label pid log _test _start _command; do
        [[ "${label}" == "label" || -z "${pid}" ]] && continue
        process_alive "${pid}" || continue
        printf 'process: pid=%s label=%s log=%s\n' "${pid}" "${label}" "${log}"
    done < "${manifest}"
}

preview_retained_processes() {
    local target_run_id="${1:-${RUN_ID}}"
    local manifest run_id
    if [[ -n "${target_run_id}" ]]; then
        for manifest in \
            "${RETAINED_DIR}/${target_run_id}/manifest.tsv" \
            "${LOG_DIR}/${target_run_id}/manifest.tsv"; do
            preview_manifest_processes "${manifest}"
        done
        return 0
    fi
    while IFS= read -r manifest; do
        [[ -n "${manifest}" ]] || continue
        run_id="$(basename "$(dirname "${manifest}")")"
        printf 'run: %s\n' "${run_id}"
        preview_manifest_processes "${manifest}"
    done < <(
        find "${RETAINED_DIR}" -mindepth 2 -maxdepth 2 -type f \
            -name manifest.tsv -print 2>/dev/null | sort
    )
}

run_monitoring_cleanup() {
    local status=0
    local -a dry_run_args=()
    if [[ "${CLEANUP_DRY_RUN}" == "true" ]]; then
        dry_run_args+=(--dry-run)
    fi
    local -a run_dirs=()
    local run_dir run_id
    if [[ -n "${RUN_ID}" ]]; then
        for run_dir in \
            "${LOG_DIR}/${RUN_ID}-push" \
            "${LOG_DIR}/${RUN_ID}-pull"; do
            [[ -f "${run_dir}/state.env" ]] && run_dirs+=("${run_dir}")
        done
    elif [[ -d "${LOG_DIR}" ]]; then
        while IFS= read -r run_dir; do
            [[ -f "${run_dir}/state.env" ]] && run_dirs+=("${run_dir}")
        done < <(
            find "${LOG_DIR}" -mindepth 1 -maxdepth 1 -type d \
                \( -name '*-push' -o -name '*-pull' \) -print 2>/dev/null | sort
        )
    fi
    for run_dir in ${run_dirs[@]+"${run_dirs[@]}"}; do
        run_id="$(basename "${run_dir}")"
        printf '[cleanup] monitoring run=%s\n' "${run_id}"
        if ! env \
            POLARIS_CONSOLE_TOKEN="${CLEANUP_TOKEN}" \
            POLARIS_TOKEN="${CLEANUP_TOKEN}" \
            bash "${ROOT_DIR}/integration/monitoring/cleanup.sh" \
            --log-dir "${LOG_DIR}" \
            --run-id "${run_id}" \
            ${dry_run_args[@]+"${dry_run_args[@]}"}; then
            status=1
        fi
    done
    return "${status}"
}

declare -a RECORDED_SKILL_FILES=()

collect_recorded_skill_files() {
    local -a roots=()
    if [[ -n "${RUN_ID}" ]]; then
        roots+=("${LOG_DIR}/${RUN_ID}" "${RETAINED_DIR}/${RUN_ID}")
    else
        roots+=("${LOG_DIR}" "${RETAINED_DIR}")
    fi
    local root file parent_real root_real
    for root in ${roots[@]+"${roots[@]}"}; do
        [[ -d "${root}" ]] || continue
        root_real="$(cd "${root}" && pwd -P)"
        while IFS= read -r -d '' file; do
            [[ -L "${file}" ]] && {
                echo "skip symlink Skill state: ${file}" >&2
                continue
            }
            parent_real="$(cd "$(dirname "${file}")" 2>/dev/null && pwd -P)" || continue
            case "${parent_real}/" in
                "${root_real}/"*) RECORDED_SKILL_FILES+=("${file}") ;;
            esac
        done < <(
            find "${root}" -type f -path '*/.runtime/skills/*.json' -print0 2>/dev/null
        )
    done
}

cleanup_recorded_skills() {
    local status=0
    local file state_version state_server state_namespace state_run_id
    local fixture_id skill_name skill_version
    for file in ${RECORDED_SKILL_FILES[@]+"${RECORDED_SKILL_FILES[@]}"}; do
        if ! jq -e '
            type == "object" and
            .version == 1 and
            (.server | type == "string" and length > 0) and
            (.namespace | type == "string" and test("^[A-Za-z0-9._-]+$")) and
            (.run_id | type == "string" and test("^[A-Za-z0-9._-]+$")) and
            (.fixture_id | type == "string" and test("^[A-Za-z0-9._-]+$")) and
            (.created.skill.name | type == "string" and test("^[A-Za-z0-9._-]+$")) and
            (.created.skill.version | type == "string" and test("^[A-Za-z0-9._+-]+$"))
        ' "${file}" >/dev/null 2>&1; then
            echo "skip invalid Skill state: ${file}" >&2
            status=1
            continue
        fi
        IFS=$'\t' read -r state_version state_server state_namespace state_run_id \
            fixture_id skill_name skill_version < <(
                jq -r '[
                    .version,
                    .server,
                    .namespace,
                    .run_id,
                    .fixture_id,
                    .created.skill.name,
                    .created.skill.version
                ] | @tsv' "${file}"
            )
        if [[ "${state_namespace}" != "${CLEANUP_NAMESPACE}" ||
            "${state_server}" != "${CLEANUP_SERVER}" ]]; then
            echo "skip Skill state with mismatched environment: ${file}" >&2
            status=1
            continue
        fi
        if [[ -n "${RUN_ID}" && "${state_run_id}" != "${RUN_ID}" ]]; then
            echo "skip Skill state for another run: ${file}" >&2
            status=1
            continue
        fi
        printf '[cleanup] skill state=%s namespace=%s name=%s@%s run=%s fixture=%s\n' \
            "${file}" "${state_namespace}" "${skill_name}" "${skill_version}" \
            "${state_run_id}" "${fixture_id}"
        if cleanup_delete_skill \
            "${skill_name}" "${state_run_id}" "${fixture_id}" "${skill_version}"; then
            if [[ "${CLEANUP_DRY_RUN}" != "true" ]]; then
                rm -f "${file}"
            fi
        else
            status=1
        fi
    done
    return "${status}"
}

cleanup_add_run_resources() {
    local run_id="$1"
    local prefix
    for prefix in \
        a2a \
        auto-billing \
        auto-order \
        auto-coordinator \
        mcp \
        mcp-lifecycle \
        skill-agent \
        mounted-skill-agent \
        skill-published-agent \
        skill-mounted-agent \
        skill-console-agent \
        a2a-dynamic-skill-agent \
        agent-a \
        agent-b \
        agentcard-10 \
        agentcard-03 \
        agentcard-noserve \
        agentcard-skill \
        a2a-v0; do
        local service="gan-e2e-${run_id}-${prefix}"
        case "${prefix}" in
            mcp|mcp-lifecycle) cleanup_add_service "${service}" true ;;
            *) cleanup_add_service "${service}" ;;
        esac
    done
    local skill_suffix
    for skill_suffix in \
        skill \
        mounted-skill; do
        cleanup_add_skill "gan-e2e-${run_id}-${skill_suffix}"
    done
}

discover_run_ids() {
    local base directory
    for base in "${RETAINED_DIR}" "${LOG_DIR}"; do
        [[ -d "${base}" ]] || continue
        while IFS= read -r directory; do
            [[ -n "${directory}" ]] || continue
            local run_id
            run_id="$(basename "${directory}")"
            [[ "${run_id}" =~ ^[A-Za-z0-9._-]+$ ]] || continue
            case "${run_id}" in
                *-push|*-pull|*-auto-discovery-run) continue ;;
            esac
            printf '%s\n' "${run_id}"
        done < <(
            find "${base}" -mindepth 1 -maxdepth 1 -type d -print 2>/dev/null
        )
    done | sort -u
}

declare -a FIXTURE_STATE_FILES=()

collect_fixture_state_files() {
    local -a roots=()
    if [[ -n "${RUN_ID}" ]]; then
        roots+=("${LOG_DIR}/${RUN_ID}" "${RETAINED_DIR}/${RUN_ID}")
    else
        roots+=("${LOG_DIR}" "${RETAINED_DIR}")
    fi
    local root file parent_real root_real
    for root in ${roots[@]+"${roots[@]}"}; do
        [[ -d "${root}" ]] || continue
        root_real="$(cd "${root}" && pwd -P)"
        while IFS= read -r -d '' file; do
            [[ -L "${file}" ]] && {
                echo "skip symlink fixture state: ${file}" >&2
                continue
            }
            parent_real="$(cd "$(dirname "${file}")" 2>/dev/null && pwd -P)" || continue
            case "${parent_real}/" in
                "${root_real}/"*) FIXTURE_STATE_FILES+=("${file}") ;;
            esac
        done < <(
            find "${root}" -type f -name fixtures.json -print0 2>/dev/null
        )
    done
}

cleanup_shared_fixtures() {
    local status=0
    local file state_server state_namespace args
    for file in ${FIXTURE_STATE_FILES[@]+"${FIXTURE_STATE_FILES[@]}"}; do
        if ! jq -e 'type == "object" and .version == 1' "${file}" >/dev/null 2>&1; then
            echo "skip invalid fixture state: ${file}" >&2
            status=1
            continue
        fi
        state_server="$(jq -r '.server // ""' "${file}")"
        state_namespace="$(jq -r '.namespace // ""' "${file}")"
        if [[ "${state_server}" != "${CLEANUP_SERVER}" ||
            "${state_namespace}" != "${CLEANUP_NAMESPACE}" ]]; then
            echo "skip fixture state with mismatched environment: ${file}" >&2
            status=1
            continue
        fi
        args=(cleanup --state "${file}")
        if [[ "${CLEANUP_DRY_RUN}" == "true" ]]; then
            args+=(--dry-run)
        fi
        "${CLOUD_DIR}/fixtures.sh" "${args[@]}" || status=1
    done
    return "${status}"
}

CLEANUP_PRE_STATUS=0
cleanup_before_delete() {
    local status=0
    if [[ "${CLEANUP_DRY_RUN}" == "true" ]]; then
        preview_retained_processes
    else
        stop_retained_processes || status=1
    fi
    cleanup_shared_fixtures || status=1
    cleanup_recorded_skills || status=1
    run_monitoring_cleanup || status=1
    CLEANUP_PRE_STATUS="${status}"
    return 0
}

cleanup_usage() {
    cat <<'EOF'
Usage: ./integration/cloud/cleanup.sh [options]
  --run-id ID                limit cleanup to resources recorded for one run
  --stop-processes           stop retained test processes without requiring Polaris
  --service NAME             additional service to delete
  --contract-service NAME    additional service whose contracts to delete
  --skill NAME               additional Skill to delete
  -f, --force                apply without prompting
  --dry-run                  query and print the planned cleanup
  --delete-services          required to delete remote resources
                             (--delete-service is an alias)
  --polaris-server HOST      required with --delete-service
  --polaris-http-port PORT   Console HTTP port (default 8090)
  --namespace NAME           integration namespace
  --owner NAME               expected Skill owner
  --polaris-token TOKEN      Console token

Without --run-id, --delete-services scans every recorded retained run and
shared fixture state under integration/cloud/.logs and
integration/cloud/.retained.
With --run-id, it stops that run's retained test processes, verifies recorded
shared Skill fixtures before deleting them, cleans retained monitoring
processes/resources, and removes the run's recorded services and legacy Skills.
Ownership metadata, run ID, fixture ID and Skill version are checked before
deletion. Without --delete-services only recorded test processes are stopped;
remote resources are left untouched.
EOF
}

declare -a REMAINING_ARGS=()
RUN_ID=""
STOP_PROCESSES=false
while [[ $# -gt 0 ]]; do
    case "$1" in
        --run-id=*)
            RUN_ID="${1#*=}"
            shift
            ;;
        --run-id)
            RUN_ID="${2:-}"
            shift 2
            ;;
        --stop-processes)
            STOP_PROCESSES=true
            shift
            ;;
        *)
            REMAINING_ARGS+=("$1")
            shift
            ;;
    esac
done

if [[ -n "${RUN_ID}" && ! "${RUN_ID}" =~ ^[A-Za-z0-9._-]+$ ]]; then
    echo "invalid run ID: ${RUN_ID}" >&2
    exit 2
fi
if [[ -n "${RUN_ID}" ]]; then
    CLEANUP_SKILL_EXPECT_RUN_ID="${RUN_ID}"
    cleanup_add_run_resources "${RUN_ID}"
else
    while IFS= read -r discovered_run_id; do
        [[ -n "${discovered_run_id}" ]] || continue
        cleanup_add_run_resources "${discovered_run_id}"
    done < <(discover_run_ids)
fi

if ((${#REMAINING_ARGS[@]})); then
    cleanup_parse_args "${REMAINING_ARGS[@]}"
else
    cleanup_parse_args
fi

if [[ "${STOP_PROCESSES}" == "true" ]]; then
    if [[ "${CLEANUP_DELETE}" == "true" || "${CLEANUP_DRY_RUN}" == "true" ]]; then
        echo "--stop-processes cannot be combined with --delete-service or --dry-run" >&2
        exit 2
    fi
    stop_retained_processes "${RUN_ID}" || exit 1
    echo "retained test processes stopped${RUN_ID:+: ${RUN_ID}}"
    exit 0
fi

if [[ "${CLEANUP_DELETE}" != "true" ]]; then
    stop_retained_processes "${RUN_ID}" || exit 1
    cleanup_run
    exit 0
fi

collect_recorded_skill_files
collect_fixture_state_files
if [[ "${CLEANUP_DRY_RUN}" == "true" ]]; then
    echo "recorded shared fixtures: ${#FIXTURE_STATE_FILES[@]}"
    echo "recorded legacy case-level Skills: ${#RECORDED_SKILL_FILES[@]}"
fi

cleanup_status=0
cleanup_run || cleanup_status=$?
if ((cleanup_status == 0 && CLEANUP_PRE_STATUS != 0)); then
    cleanup_status="${CLEANUP_PRE_STATUS}"
fi
exit "${cleanup_status}"
