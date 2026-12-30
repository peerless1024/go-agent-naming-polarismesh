#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${script_dir}/lib.sh"
scratch="$(mktemp -d "${TMPDIR:-/tmp}/summarize-results.XXXXXX")"
trap 'rm -rf "${scratch}"' EXIT

write_manifest() {
    local path="$1"
    local run_id="$2"
    local exit_code="$3"
    mkdir -p "$(dirname "${path}")"
    jq -n \
        --arg run_id "${run_id}" \
        --argjson exit_code "${exit_code}" '
        {
            run_id: $run_id,
            package: "go-agent-naming-integration-test",
            server: "127.0.0.1",
            grpc_port: "8091",
            http_port: "8090",
            namespace: "go-agent-naming-e2e",
            selected_cases: "all",
            started_at: "2026-12-30T08:00:00Z",
            finished_at: "2026-12-30T08:01:00Z",
            exit_code: $exit_code,
            retain: true,
            monitoring_mode: "push",
            monitoring_scenario: "success",
            fixtures: {prepared: true, external: false, retained: true, cleanup_exit_code: null}
        }' > "${path}"
}

write_result() {
    local path="$1"
    local scenario="$2"
    local status="$3"
    local code="$4"
    local retained="$5"
    mkdir -p "$(dirname "${path}")"
    jq -n \
        --arg scenario "${scenario}" \
        --arg status "${status}" \
        --argjson code "${code}" \
        --argjson retained "${retained}" '
        {
            scenario: $scenario,
            status: $status,
            code: $code,
            retained: $retained,
            duration_seconds: 1,
            log: ($scenario + "/log/case.log"),
            path: ($scenario + "/result.json")
        }' > "${path}"
}

run_dir="${scratch}/run"
write_manifest "${run_dir}/manifest.json" "report-mixed" 0
write_result "${run_dir}/a2a/TestPassed/result.json" "a2a/TestPassed" passed 0 true
write_result "${run_dir}/skill/TestFailed/result.json" "skill/TestFailed" failed 7 false
write_result "${run_dir}/monitoring/result.json" "monitoring/push/success" passed 0 true
mkdir -p "${run_dir}/monitoring"
jq -n '{
    mode: "push",
    scenario: "success",
    metrics_verified: true,
    series: 4,
    samples: 28,
    exit_code: 0
}' > "${run_dir}/monitoring/summary.json"

bash "${script_dir}/summarize-results.sh" \
    --collect --output "${run_dir}/analysis.txt" "${run_dir}" > "${scratch}/output.txt"
cmp "${scratch}/output.txt" "${run_dir}/analysis.txt"
jq -e '
    .passed == 2 and .failed == 1 and (.results | length) == 3 and
    .metrics_verified == true and .series == 4 and .samples == 28 and
    .missing_results == false
' "${run_dir}/summary.json" >/dev/null
grep -Fq "# Polaris Go Agent Cloud E2E Result" "${run_dir}/analysis.txt"
grep -Fq "Result: 2 passed, 1 failed" "${run_dir}/analysis.txt"
grep -Fq "Metrics verified: true" "${run_dir}/analysis.txt"
grep -Fq "Series / samples: 4 / 28" "${run_dir}/analysis.txt"
grep -Fq "| a2a/TestPassed | passed | 0 | yes | 1s | a2a/TestPassed/log/case.log |" \
    "${run_dir}/analysis.txt"
grep -Fq "Failed cases: skill/TestFailed (failed, code=7)" "${run_dir}/analysis.txt"

strict_rc=0
bash "${script_dir}/summarize-results.sh" --strict "${run_dir}" >/dev/null || strict_rc=$?
[[ "${strict_rc}" -ne 0 ]]

runner_failed="${scratch}/runner-failed"
write_manifest "${runner_failed}/manifest.json" "runner-failed" 2
write_result "${runner_failed}/a2a/TestPassed/result.json" "a2a/TestPassed" passed 0 false
strict_rc=0
bash "${script_dir}/summarize-results.sh" --collect --strict \
    "${runner_failed}" >/dev/null || strict_rc=$?
[[ "${strict_rc}" -ne 0 ]]
jq -e '.passed == 1 and .failed == 0 and .missing_results == false' \
    "${runner_failed}/summary.json" >/dev/null

missing="${scratch}/missing"
write_manifest "${missing}/manifest.json" "missing-results" 0
strict_rc=0
bash "${script_dir}/summarize-results.sh" --collect --strict \
    "${missing}" >/dev/null || strict_rc=$?
[[ "${strict_rc}" -ne 0 ]]
jq -e '.missing_results == true' "${missing}/summary.json" >/dev/null
grep -Fq "No case result.json was found." "${missing}/analysis.txt"

passing="${scratch}/passing"
write_manifest "${passing}/manifest.json" "passing" 0
write_result "${passing}/a2a/TestPassed/result.json" "a2a/TestPassed" passed 0 false
bash "${script_dir}/summarize-results.sh" --collect --strict \
    "${passing}" >/dev/null
jq -e '.passed == 1 and .failed == 0' "${passing}/summary.json" >/dev/null

push_dir="${scratch}/monitoring-push"
mkdir -p "${push_dir}/push-receipts"
prometheus_text=""
for index in 1 2 3 4; do
    prometheus_text+="upstream_rq_total{series=\"${index}\"} 1"$'\n'
done
for index in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20 21 22 23 24; do
    prometheus_text+="upstream_rq_success{series=\"${index}\"} 1"$'\n'
done
jq -n --arg text "${prometheus_text}" '{prometheus_text: $text}' \
    > "${push_dir}/push-receipts/batch.json"
metrics="$(cloud_count_monitoring_metrics push "${push_dir}")"
[[ "${metrics}" == $'4\t28' ]]

pull_dir="${scratch}/monitoring-pull"
mkdir -p "${pull_dir}"
printf '%s\n' \
    'upstream_rq_total{series="1"} 1' \
    'upstream_rq_total{series="2"} 1' \
    'upstream_rq_success{series="1"} 1' \
    'upstream_rq_success{series="2"} 1' > "${pull_dir}/pull.metrics"
metrics="$(cloud_count_monitoring_metrics pull "${pull_dir}")"
[[ "${metrics}" == $'2\t4' ]]

echo "[OK] summarize-results collected cases, monitoring metrics and strict status verified"
