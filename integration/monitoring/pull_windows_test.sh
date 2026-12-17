#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${script_dir}/lib.sh"

scratch="$(mktemp -d "${TMPDIR:-/tmp}/monitoring-pull-windows.XXXXXX")"
trap 'rm -rf "${scratch}"' EXIT

labels='{callee_service="agent",callee_method="SendMessage",callee_tool="",callee_instance="127.0.0.1:1",callee_instance_type="agent",callee_result_code="0",callee_result="success"}'
write_window() {
    local file="$1"
    local duration="$2"
    printf '%s\n' \
        "upstream_rq_total${labels} 1" \
        "upstream_rq_success${labels} 1" \
        "upstream_rq_4xx${labels} 0" \
        "upstream_rq_5xx${labels} 0" \
        "upstream_rq_timeout${labels} ${duration}" \
        "upstream_rq_max_timeout${labels} ${duration}" \
        "upstream_rq_min_timeout${labels} ${duration}" > "${file}"
}

write_window "${scratch}/window-1.metrics" 20.000001
write_window "${scratch}/window-2.metrics" 120.000003
merge_pull_windows "${scratch}/merged.metrics" \
    "${scratch}/window-1.metrics" "${scratch}/window-2.metrics"

printf '%s\n' \
    '# HELP unrelated_metric unrelated' \
    'unrelated_metric 1' \
    "upstream_rq_total${labels} 1" > "${scratch}/full-snapshot.metrics"
normalize_pull_snapshot "${scratch}/full-snapshot.metrics" "${scratch}/normalized.metrics"
[[ "$(wc -l < "${scratch}/normalized.metrics")" == "1" ]]
grep -Fq "upstream_rq_total${labels} 1" "${scratch}/normalized.metrics"
! grep -Fq "unrelated_metric" "${scratch}/normalized.metrics"

AGENT_SERVICE=agent
verify_series_counts "${scratch}/merged.metrics" agent agent SendMessage "" \
    success 0 true 2 2 0 0 multi

duration_relation_matches 140.000004 120.000003 20.000001 multi
duration_relation_matches 20.000001 20.000001 20.000001 single
if duration_relation_matches 20.000003 20.000001 20.000001 single; then
    echo "single-call comparison accepted a two-nanosecond difference" >&2
    exit 1
fi

merge_pull_windows "${scratch}/empty.metrics"
[[ ! -s "${scratch}/empty.metrics" ]]

echo "[OK] Pull window merging and duration tolerance verified"
