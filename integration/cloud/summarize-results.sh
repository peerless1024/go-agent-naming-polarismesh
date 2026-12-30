#!/usr/bin/env bash
set -euo pipefail

usage() {
    cat <<'EOF'
Usage: ./integration/cloud/summarize-results.sh [options] RUN_DIR

Options:
  --collect          Rebuild RUN_DIR/summary.json from per-case result.json files
  --output FILE      Write the human-readable report to FILE
                     (default: RUN_DIR/analysis.txt)
  --strict           Exit non-zero when the runner or any case failed
  -h, --help         Show this help

The summary includes all result.json files below RUN_DIR and, when present,
RUN_DIR/monitoring/summary.json (metrics_verified, series and samples).
EOF
}

die() {
    printf '[report] ERROR: %s\n' "$*" >&2
    exit 2
}

COLLECT=false
STRICT=false
OUTPUT=""
RUN_DIR=""

while (($# > 0)); do
    case "$1" in
        --collect)
            COLLECT=true
            shift
            ;;
        --strict)
            STRICT=true
            shift
            ;;
        --output=*)
            OUTPUT="${1#*=}"
            shift
            ;;
        --output)
            (($# >= 2)) || die "$1 requires a file"
            OUTPUT="$2"
            shift 2
            ;;
        -h|--help)
            usage
            exit 0
            ;;
        -*)
            die "unknown option: $1"
            ;;
        *)
            [[ -z "${RUN_DIR}" ]] || die "unexpected extra argument: $1"
            RUN_DIR="$1"
            shift
            ;;
    esac
done

[[ -n "${RUN_DIR}" ]] || {
    usage >&2
    exit 2
}
command -v jq >/dev/null 2>&1 || die "jq is required"
[[ -d "${RUN_DIR}" ]] || die "run directory not found: ${RUN_DIR}"
RUN_DIR="$(cd "${RUN_DIR}" && pwd)"
OUTPUT="${OUTPUT:-${RUN_DIR}/analysis.txt}"

write_atomic() {
    local path="$1"
    local content="$2"
    local temporary="${path}.tmp.$$"
    mkdir -p "$(dirname "${path}")"
    printf '%s\n' "${content}" > "${temporary}"
    mv -f "${temporary}" "${path}"
}

collect_results() {
    local -a result_files=()
    local path
    while IFS= read -r path; do
        [[ -n "${path}" ]] && result_files+=("${path}")
    done < <(find "${RUN_DIR}" -type f -name result.json -print | LC_ALL=C sort)

    local results='[]'
    if ((${#result_files[@]} > 0)); then
        results="$(jq -s '.' "${result_files[@]}")"
    fi

    local collected
    collected="$(jq -n --argjson results "${results}" '
        ($results | map(select(.status == "passed")) | length) as $passed |
        {
            passed: $passed,
            failed: (($results | length) - $passed),
            results: $results,
            missing_results: (($results | length) == 0)
        }')"

    local monitoring="${RUN_DIR}/monitoring/summary.json"
    if [[ -f "${monitoring}" ]] && jq -e . "${monitoring}" >/dev/null 2>&1; then
        collected="$(jq --slurpfile monitoring "${monitoring}" '
            . + {
                metrics_verified: ($monitoring[0].metrics_verified // false),
                series: ($monitoring[0].series // 0),
                samples: ($monitoring[0].samples // 0)
            }' <<<"${collected}")"
    fi
    printf '%s' "${collected}"
}

COLLECTED_JSON="$(collect_results)"
if [[ "${COLLECT}" == "true" ]]; then
    write_atomic "${RUN_DIR}/summary.json" "${COLLECTED_JSON}"
    SUMMARY_JSON="${COLLECTED_JSON}"
elif [[ -f "${RUN_DIR}/summary.json" ]] &&
    jq -e . "${RUN_DIR}/summary.json" >/dev/null 2>&1; then
    SUMMARY_JSON="$(jq -c . "${RUN_DIR}/summary.json")"
else
    SUMMARY_JSON="${COLLECTED_JSON}"
fi

if [[ -f "${RUN_DIR}/manifest.json" ]] &&
    jq -e . "${RUN_DIR}/manifest.json" >/dev/null 2>&1; then
    MANIFEST_JSON="$(jq -c . "${RUN_DIR}/manifest.json")"
else
    MANIFEST_JSON='{}'
fi

manifest_string() {
    local key="$1"
    local fallback="${2:-<unknown>}"
    jq -r --arg key "${key}" --arg fallback "${fallback}" '
        if (.[$key] == null) then
            $fallback
        else
            (.[$key] | tostring)
        end
    ' <<<"${MANIFEST_JSON}"
}

generate_report() {
    local run_id package server grpc_port http_port namespace selected
    local started finished exit_code retain monitoring_mode monitoring_scenario
    local server_display
    run_id="$(manifest_string run_id)"
    package="$(manifest_string package)"
    server="$(manifest_string server)"
    grpc_port="$(manifest_string grpc_port 8091)"
    http_port="$(manifest_string http_port 8090)"
    namespace="$(manifest_string namespace)"
    selected="$(manifest_string selected_cases all)"
    started="$(manifest_string started_at)"
    finished="$(manifest_string finished_at)"
    exit_code="$(manifest_string exit_code)"
    retain="$(jq -r 'if .retain == true then "true" else "false" end' <<<"${MANIFEST_JSON}")"
    monitoring_mode="$(manifest_string monitoring_mode none)"
    monitoring_scenario="$(manifest_string monitoring_scenario success)"

    if [[ "${server}" == "<unknown>" ]]; then
        server_display="${server}"
    else
        server_display="${server}:${grpc_port} (Console :${http_port})"
    fi

    local passed failed result_count
    passed="$(jq -r '.passed // 0' <<<"${SUMMARY_JSON}")"
    failed="$(jq -r '.failed // 0' <<<"${SUMMARY_JSON}")"
    result_count="$(jq -r '.results | length' <<<"${SUMMARY_JSON}")"

    printf '# Polaris Go Agent Cloud E2E Result\n\n'
    printf -- '- Run directory: %s\n' "${RUN_DIR}"
    printf -- '- Run ID: %s\n' "${run_id}"
    printf -- '- Package: %s\n' "${package}"
    printf -- '- Server: %s\n' "${server_display}"
    printf -- '- Namespace: %s\n' "${namespace}"
    printf -- '- Selected cases: %s\n' "${selected}"
    printf -- '- Started: %s\n' "${started}"
    printf -- '- Finished: %s\n' "${finished}"
    printf -- '- Runner exit code: %s\n' "${exit_code}"
    printf -- '- Retain: %s\n' "${retain}"
    if [[ "${monitoring_mode}" != "none" && "${monitoring_mode}" != "<unknown>" ]]; then
        printf -- '- Monitoring: %s / %s\n' "${monitoring_mode}" "${monitoring_scenario}"
    fi
    if jq -e 'has("metrics_verified")' <<<"${SUMMARY_JSON}" >/dev/null; then
        printf -- '- Metrics verified: %s\n' \
            "$(jq -r '.metrics_verified // false' <<<"${SUMMARY_JSON}")"
    fi
    if jq -e 'has("series") or has("samples")' <<<"${SUMMARY_JSON}" >/dev/null; then
        printf -- '- Series / samples: %s / %s\n' \
            "$(jq -r '.series // 0' <<<"${SUMMARY_JSON}")" \
            "$(jq -r '.samples // 0' <<<"${SUMMARY_JSON}")"
    fi

    local fixture_summary
    fixture_summary="$(jq -r '
        if .fixtures == null then ""
        elif .fixtures.retained == true then "retained"
        elif .fixtures.external == true then "external"
        elif .fixtures.prepared == true then
            if .fixtures.cleanup_exit_code == 0 then "cleaned"
            elif .fixtures.cleanup_exit_code != null then "cleanup_failed"
            else "prepared"
            end
        else "" end
    ' <<<"${MANIFEST_JSON}")"
    if [[ -n "${fixture_summary}" ]]; then
        printf -- '- Shared fixture: %s\n' "${fixture_summary}"
    fi
    local retained_manifest cleanup_command run_error
    retained_manifest="$(manifest_string retained_manifest "")"
    cleanup_command="$(manifest_string cleanup_command "")"
    run_error="$(manifest_string error "")"
    if [[ -n "${retained_manifest}" ]]; then
        printf -- '- Retained manifest: %s\n' "${retained_manifest}"
    fi
    if [[ -n "${cleanup_command}" ]]; then
        printf -- '- Cleanup command: %s\n' "${cleanup_command}"
    fi

    printf '\nResult: %s passed, %s failed\n' "${passed}" "${failed}"
    if [[ -n "${run_error}" ]]; then
        printf '\nError: %s\n' "${run_error}"
    fi

    if [[ "${result_count}" == "0" ]]; then
        printf '\nNo case result.json was found. Inspect the aggregate log and case log directories.\n'
    else
        printf '\n| Scenario | Status | Code | Retained | Duration | Log |\n'
        printf '| --- | --- | ---: | --- | ---: | --- |\n'
        local scenario status code retained duration log
        while IFS=$'\t' read -r scenario status code retained duration log; do
            printf '| %s | %s | %s | %s | %s | %s |\n' \
                "${scenario}" "${status}" "${code}" "${retained}" "${duration}" "${log}"
        done < <(jq -r '
            .results[] | [
                (.scenario // "<unknown>"),
                (.status // "<unknown>"),
                (if .code == null then "<unknown>" else (.code | tostring) end),
                (if .retained == true then "yes" else "no" end),
                (if .duration_seconds == null then "-"
                 else ((.duration_seconds | tostring) + "s") end),
                (.log // "")
            ] | @tsv
        ' <<<"${SUMMARY_JSON}")

        local failed_cases
        failed_cases="$(jq -r '
            [.results[] | select(.status != "passed") |
                ((.scenario // "<unknown>") + " (" + (.status // "unknown") +
                 (if .code == null then "" else (", code=" + (.code | tostring)) end) + ")")]
            | join(", ")
        ' <<<"${SUMMARY_JSON}")"
        if [[ -n "${failed_cases}" ]]; then
            printf '\nFailed cases: %s\n' "${failed_cases}"
        fi
    fi

    local inspect_order
    inspect_order='Inspect order: summary.json -> per-case result.json -> aggregate log -> case log -> polaris/log'
    if [[ "${monitoring_mode}" != "none" && "${monitoring_mode}" != "<unknown>" ]]; then
        inspect_order="${inspect_order}; monitoring: ${run_id}-${monitoring_mode}/run.log -> push-receipts or pull.metrics"
    fi
    printf '\n%s.\n' "${inspect_order}"
}

REPORT_TEXT="$(generate_report)"
write_atomic "${OUTPUT}" "${REPORT_TEXT}"
printf '%s\n' "${REPORT_TEXT}"

if [[ "${STRICT}" == "true" ]]; then
    failed="$(jq -r '.failed // 0' <<<"${SUMMARY_JSON}")"
    missing="$(jq -r '.missing_results // false' <<<"${SUMMARY_JSON}")"
    exit_code="$(jq -r 'if .exit_code == null then "" else (.exit_code | tostring) end' <<<"${MANIFEST_JSON}")"
    if [[ "${failed}" != "0" || "${missing}" == "true" ]]; then
        exit 1
    fi
    if [[ -n "${exit_code}" && "${exit_code}" != "0" ]]; then
        exit 1
    fi
fi
