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

printf '%s\n' \
    $'HTTP/1.1 200 OK' \
    $'X-Polaris-Metrics-Window-ID: process-1\r' \
    $'\r' > "${scratch}/headers.txt"
[[ "$(pull_window_id "${scratch}/headers.txt")" == "process-1" ]]

AGENT_SERVICE=agent
write_window "${scratch}/identical.metrics" 20.000001
capture_pull_window "${scratch}/capture" window-1 "${scratch}/identical.metrics"
capture_pull_window "${scratch}/capture" window-1 "${scratch}/identical.metrics"
capture_pull_window "${scratch}/capture" window-2 "${scratch}/identical.metrics"
[[ "$(find "${scratch}/capture/pull.windows" -type f -name 'window-*.metrics' | wc -l | tr -d ' ')" == "2" ]]
[[ "$(grep -c . "${scratch}/capture/pull.window-ids")" == "2" ]]

verify_series_counts "${scratch}/merged.metrics" agent agent SendMessage "" \
    success 0 true 2 2 0 0 multi
for metric in upstream_rq_total upstream_rq_success; do
    assert_metric_exact "${scratch}/capture/pull.metrics" "${metric}" agent agent \
        SendMessage "" success 0 true 2
done
for metric in upstream_rq_4xx upstream_rq_5xx; do
    assert_metric_exact "${scratch}/capture/pull.metrics" "${metric}" agent agent \
        SendMessage "" success 0 true 0
done
sum="$(metric_value "${scratch}/capture/pull.metrics" upstream_rq_timeout agent agent \
    SendMessage "" success 0 true)"
max="$(metric_value "${scratch}/capture/pull.metrics" upstream_rq_max_timeout agent agent \
    SendMessage "" success 0 true)"
min="$(metric_value "${scratch}/capture/pull.metrics" upstream_rq_min_timeout agent agent \
    SendMessage "" success 0 true)"
awk -v sum="${sum}" -v max="${max}" -v min="${min}" '
    function abs(value) { return value < 0 ? -value : value }
    BEGIN {
        exit !(abs((sum + 0) - 40.000002) <= 0.000001 &&
            abs((max + 0) - 20.000001) <= 0.000001 &&
            abs((min + 0) - 20.000001) <= 0.000001)
    }
'

duration_relation_matches 140.000004 120.000003 20.000001 multi
duration_relation_matches 20.000001 20.000001 20.000001 single
if duration_relation_matches 20.000003 20.000001 20.000001 single; then
    echo "single-call comparison accepted a two-nanosecond difference" >&2
    exit 1
fi

merge_pull_windows "${scratch}/empty.metrics"
[[ ! -s "${scratch}/empty.metrics" ]]

echo "[OK] Pull window merging and duration tolerance verified"
