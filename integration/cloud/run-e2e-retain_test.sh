#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
scratch="$(mktemp -d "${TMPDIR:-/tmp}/run-e2e-retain.XXXXXX")"
trap 'rm -rf "${scratch}"' EXIT
export STUB_ROOT="${scratch}"
export POLARIS_E2E_LOG_DIR="${scratch}/logs"
export POLARIS_E2E_RETAINED_DIR="${scratch}/retained"
export PATH="${scratch}/bin:${PATH}"
mkdir -p \
    "${POLARIS_E2E_LOG_DIR}" \
    "${POLARIS_E2E_RETAINED_DIR}" \
    "${scratch}/bin" \
    "${scratch}/remote-skills"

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
