#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
scratch="$(mktemp -d "${TMPDIR:-/tmp}/run-e2e-retain.XXXXXX")"
trap 'rm -rf "${scratch}"' EXIT
export STUB_ROOT="${scratch}"
export POLARIS_E2E_LOG_DIR="${scratch}/logs"
export POLARIS_E2E_RETAINED_DIR="${scratch}/retained"
export POLARIS_E2E_ARCHIVE_DIR="${scratch}/dist"
export PATH="${scratch}/bin:${PATH}"
mkdir -p \
    "${POLARIS_E2E_LOG_DIR}" \
    "${POLARIS_E2E_RETAINED_DIR}" \
    "${POLARIS_E2E_ARCHIVE_DIR}" \
    "${scratch}/bin" \
    "${scratch}/remote-skills"

verify_archive() {
    local archive="$1"
    local checksum="${archive}.sha256"
    [[ -s "${archive}" && -s "${checksum}" ]]
    if command -v sha256sum >/dev/null 2>&1; then
        (cd "$(dirname "${archive}")" && sha256sum -c "$(basename "${checksum}")")
    else
        (cd "$(dirname "${archive}")" && shasum -a 256 -c "$(basename "${checksum}")")
    fi
}

cat > "${scratch}/bin/curl" <<'STUB_CURL'
#!/usr/bin/env bash
set -euo pipefail
method=GET
url=""
payload=""
namespace=""
name=""
while [[ $# -gt 0 ]]; do
    case "$1" in
        -X) method="$2"; shift 2 ;;
        -d) payload="$2"; shift 2 ;;
        -H|--max-time) shift 2 ;;
        --data-urlencode)
            case "$2" in
                namespace=*) namespace="${2#*=}" ;;
                name=*) name="${2#*=}" ;;
            esac
            shift 2
            ;;
        -G|-sS) shift ;;
        http://*) url="$1"; shift ;;
        *) shift ;;
    esac
done
path="${url#http://127.0.0.1:8090}"
if [[ -n "${payload}" ]]; then
    if jq -e 'type == "array"' >/dev/null 2>&1 <<<"${payload}"; then
        namespace="$(jq -r '.[0].namespace // empty' <<<"${payload}")"
        name="$(jq -r '.[0].name // empty' <<<"${payload}")"
    else
        namespace="$(jq -r '.namespace // empty' <<<"${payload}")"
        name="$(jq -r '.name // empty' <<<"${payload}")"
    fi
fi
remote="${STUB_ROOT}/remote-skills/${namespace}__${name}.json"
case "${method}:${path}" in
    POST:/naming/v1/namespaces)
        printf '{"code":200000}\n'
        ;;
    GET:/skill/v1/skills)
        if [[ -f "${remote}" ]]; then
            jq -c '{code:200000, resource:.}' "${remote}"
        else
            printf '{"code":400202,"info":"not found"}\n'
        fi
        ;;
    POST:/skill/v1/skills)
        count="$(cat "${STUB_ROOT}/create-count" 2>/dev/null || printf '0')"
        printf '%s\n' "$((count + 1))" > "${STUB_ROOT}/create-count"
        jq '. + {versionInfo: {activeVersion: ""}}' <<<"${payload}" > "${remote}"
        printf '{"code":200000}\n'
        ;;
    PUT:/skill/v1/skills/publish)
        version="$(jq -r '.version' <<<"${payload}")"
        jq --arg version "${version}" '.versionInfo.activeVersion = $version' \
            "${remote}" > "${remote}.tmp"
        mv "${remote}.tmp" "${remote}"
        count="$(cat "${STUB_ROOT}/publish-count" 2>/dev/null || printf '0')"
        printf '%s\n' "$((count + 1))" > "${STUB_ROOT}/publish-count"
        printf '{"code":200000}\n'
        ;;
    DELETE:/skill/v1/skills)
        rm -f "${remote}"
        printf '%s/%s\n' "${namespace}" "${name}" >> "${STUB_ROOT}/deletions"
        printf '{"code":200000}\n'
        ;;
    GET:/naming/v1/services)
        printf '{"code":200000,"services":[]}\n'
        ;;
    GET:/naming/v1/instances)
        printf '{"code":200000,"instances":[]}\n'
        ;;
    GET:/naming/v1/service/contracts)
        printf '{"code":200000,"data":[]}\n'
        ;;
    *)
        printf 'unexpected request: %s %s\n' "${method}" "${path}" >&2
        exit 1
        ;;
esac
STUB_CURL
chmod +x "${scratch}/bin/curl"

for binary in \
    a2a.test \
    a2a-auto-discovery.test \
    mcp.test \
    skill.test \
    a2a-agentcard.test \
    a2a-v0.test \
    monitoring.test \
    harness.test \
    agentcard-provider \
    agentcard-client; do
    cat > "${scratch}/bin/${binary}" <<'STUB_BINARY'
#!/usr/bin/env bash
set -euo pipefail
name="$(basename "$0")"
if [[ "${1:-}" == "-test.list" ]]; then
    case "${name}" in
        a2a.test) printf '%s\n' TestA2ARegistrationDiscoveryStreamingAndCancellation ;;
        a2a-auto-discovery.test) printf '%s\n' TestA2AAutoDiscoverySearchInvalidationAndInvocation ;;
        mcp.test) printf '%s\n' TestMCPMetadataContractDiscoveryAndPool ;;
        skill.test) printf '%s\n' TestPublishedSkillInstallAndModelInjection ;;
        a2a-agentcard.test) printf '%s\n' TestAgentCardMountedSkill ;;
        a2a-v0.test) printf '%s\n' TestA2AV02RegistrationDiscoveryCallAndPullMonitoring ;;
        monitoring.test) printf '%s\n' TestPullCallMetrics ;;
        harness.test) printf '%s\n' TestSharedSkillProbeText ;;
    esac
    exit 0
fi
if [[ -n "${STUB_FAIL_BINARY:-}" && "${name}" == "${STUB_FAIL_BINARY}" ]]; then
    printf 'stub failure: %s\n' "${name}" >&2
    exit 7
fi
if [[ -n "${POLARIS_E2E_KEEP_READY_FILE:-}" ]]; then
    printf 'KEEP: stub %s skill=%s@%s\n' \
        "${name}" "${POLARIS_SKILL_NAME:-}" "${POLARIS_SKILL_VERSION:-}" \
        > "${POLARIS_E2E_KEEP_READY_FILE}"
    trap 'exit 0' TERM INT HUP
    while :; do
        sleep 1
    done
fi
exit 0
STUB_BINARY
    chmod +x "${scratch}/bin/${binary}"
done

POLARIS_SERVER=127.0.0.1 \
    bash "${script_dir}/run-e2e.sh" \
    --bin-dir="${scratch}/bin" \
    --monitoring-mode=none \
    --retain > "${scratch}/verify.log" 2>&1

run_id="$(sed -n 's/^\[verify\] run_id: //p' "${scratch}/verify.log" | tail -n 1)"
[[ -n "${run_id}" ]]
manifest="${POLARIS_E2E_RETAINED_DIR}/${run_id}/manifest.tsv"
[[ -f "${manifest}" ]]
process_count="$(awk 'NR > 1 && NF > 0 {count++} END {print count + 0}' "${manifest}")"
[[ "${process_count}" -eq 8 ]]
[[ "$(cat "${scratch}/create-count")" == "1" ]]
[[ "$(cat "${scratch}/publish-count")" == "1" ]]
fixture_state="${POLARIS_E2E_LOG_DIR}/${run_id}/fixtures.json"
fixture_env="${POLARIS_E2E_LOG_DIR}/${run_id}/fixtures.env"
[[ -f "${fixture_state}" && -f "${fixture_env}" ]]
grep -Fq "shared fixture ready" "${scratch}/verify.log"

run_dir="${POLARIS_E2E_LOG_DIR}/${run_id}"
summary="${run_dir}/summary.json"
manifest_json="${run_dir}/manifest.json"
analysis="${run_dir}/analysis.txt"
[[ -s "${summary}" && -s "${manifest_json}" && -s "${analysis}" ]]
jq -e '
    .passed == 8 and .failed == 0 and (.results | length) == 8 and
    (.results | all(.status == "passed" and .retained == true and .code == 0))
' "${summary}" >/dev/null
jq -e --arg run_id "${run_id}" '
    .run_id == $run_id and .retain == true and .exit_code == 0 and
    .monitoring_mode == "none" and .fixtures.retained == true
' "${manifest_json}" >/dev/null
grep -Fq "# Polaris Go Agent Cloud E2E Result" "${scratch}/verify.log"
grep -Fq "Result: 8 passed, 0 failed" "${scratch}/verify.log"
grep -Fq "| a2a/TestA2ARegistrationDiscoveryStreamingAndCancellation | passed | 0 | yes |" \
    "${scratch}/verify.log"
[[ -s "${run_dir}/skill/TestPublishedSkillInstallAndModelInjection/result.json" ]]
archive="${POLARIS_E2E_ARCHIVE_DIR}/go-agent-naming-logs-${run_id}.tar.gz"
verify_archive "${archive}"
tar -tzf "${archive}" | grep -Fq "logs/${run_id}/analysis.txt"
tar -tzf "${archive}" | grep -Fq "logs/${run_id}/summary.json"

while IFS=$'\t' read -r _label pid _log _test _start _command; do
    [[ "${_label}" == "label" || -z "${pid}" ]] && continue
    kill -0 "${pid}"
done < "${manifest}"

bash "${script_dir}/cleanup.sh" \
    --run-id "${run_id}" \
    --delete-services --force \
    --polaris-server 127.0.0.1 --polaris-http-port 8090 > "${scratch}/cleanup.log"

while IFS=$'\t' read -r _label pid _log _test _start _command; do
    [[ "${_label}" == "label" || -z "${pid}" ]] && continue
    if kill -0 "${pid}" 2>/dev/null; then
        echo "retained process still alive after cleanup: ${pid}" >&2
        exit 1
    fi
done < "${manifest}"
[[ ! -e "${scratch}/remote-skills/go-agent-naming-e2e__gan-e2e-${run_id}-shared-skill.json" ]]
grep -Fxq "go-agent-naming-e2e/gan-e2e-${run_id}-shared-skill" "${scratch}/deletions"
grep -Fq "[verify] PASS a2a/TestA2ARegistrationDiscoveryStreamingAndCancellation" \
    "${scratch}/verify.log"
grep -Fq "retained manifest: ${manifest}" "${scratch}/verify.log"
echo "[OK] run-e2e --retain shared fixture, auto run ID, manifest and cleanup verified"

mkdir -p "${scratch}/fail-root/remote-skills"
export STUB_ROOT="${scratch}/fail-root"
fail_rc=0
STUB_FAIL_BINARY="skill.test" \
    POLARIS_E2E_LOG_DIR="${scratch}/fail-logs" \
    POLARIS_E2E_RETAINED_DIR="${scratch}/fail-retained" \
    POLARIS_SERVER=127.0.0.1 \
    bash "${script_dir}/run-e2e.sh" \
    --bin-dir="${scratch}/bin" \
    --monitoring-mode=none \
    --run-id=retain-failure-probe \
    --retain > "${scratch}/fail-verify.log" 2>&1 || fail_rc=$?
if [[ "${fail_rc}" -eq 0 ]]; then
    echo "run-e2e --retain masked a failing retained case" >&2
    exit 1
fi
grep -Fq "[verify] FAIL skill/TestPublishedSkillInstallAndModelInjection (exit=7)" \
    "${scratch}/fail-verify.log"
fail_run_dir="${scratch}/fail-logs/retain-failure-probe"
[[ -s "${fail_run_dir}/summary.json" && -s "${fail_run_dir}/manifest.json" &&
    -s "${fail_run_dir}/analysis.txt" ]]
jq -e '
    .passed == 7 and .failed == 1 and
    ([.results[] | select(
        .scenario == "skill/TestPublishedSkillInstallAndModelInjection" and
        .status == "failed" and .code == 7
    )] | length) == 1
' "${fail_run_dir}/summary.json" >/dev/null
jq -e '.exit_code != 0 and .retain == true' "${fail_run_dir}/manifest.json" >/dev/null
grep -Fq "Result: 7 passed, 1 failed" "${scratch}/fail-verify.log"
grep -Fq "| skill/TestPublishedSkillInstallAndModelInjection | failed | 7 |" \
    "${scratch}/fail-verify.log"
verify_archive "${POLARIS_E2E_ARCHIVE_DIR}/go-agent-naming-logs-retain-failure-probe.tar.gz"
POLARIS_E2E_LOG_DIR="${scratch}/fail-logs" \
    POLARIS_E2E_RETAINED_DIR="${scratch}/fail-retained" \
    bash "${script_dir}/cleanup.sh" \
    --run-id retain-failure-probe \
    --delete-services --force \
    --polaris-server 127.0.0.1 --polaris-http-port 8090 > "${scratch}/fail-cleanup.log"
echo "[OK] run-e2e --retain preserves failing case exit status"

plain_logs="${scratch}/plain-logs"
plain_archive_dir="${scratch}/plain-dist"
POLARIS_SERVER=127.0.0.1 \
    POLARIS_E2E_LOG_DIR="${plain_logs}" \
    POLARIS_E2E_RETAINED_DIR="${scratch}/plain-retained" \
    POLARIS_E2E_ARCHIVE_DIR="${plain_archive_dir}" \
    POLARIS_SKILL_NAME=shared-skill \
    POLARIS_SKILL_VERSION=1.0.0 \
    bash "${script_dir}/run-e2e.sh" \
    --bin-dir="${scratch}/bin" \
    --no-prepare-fixtures \
    --monitoring-mode=none \
    --no-archive \
    --run-id=non-retain-report > "${scratch}/plain-verify.log" 2>&1
plain_run_dir="${plain_logs}/non-retain-report"
jq -e '
    .passed == 8 and .failed == 0 and (.results | length) == 8 and
    (.results | all(.status == "passed" and .retained == false and .code == 0))
' "${plain_run_dir}/summary.json" >/dev/null
jq -e '
    .retain == false and .exit_code == 0 and .fixtures.external == true
' "${plain_run_dir}/manifest.json" >/dev/null
grep -Fq "Result: 8 passed, 0 failed" "${scratch}/plain-verify.log"
[[ ! -e "${plain_archive_dir}/go-agent-naming-logs-non-retain-report.tar.gz" ]]
echo "[OK] run-e2e report and --no-archive verified for non-retained runs"
