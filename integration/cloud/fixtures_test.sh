#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
scratch="$(mktemp -d "${TMPDIR:-/tmp}/cloud-fixtures.XXXXXX")"
trap 'rm -rf "${scratch}"' EXIT
export STUB_ROOT="${scratch}"
export PATH="${scratch}/bin:${PATH}"
mkdir -p "${scratch}/bin" "${scratch}/remote-skills"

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
path="${url#http://polaris.test:8090}"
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
    *)
        printf 'unexpected request: %s %s %s\n' "${method}" "${path}" "${payload}" >&2
        exit 1
        ;;
esac
STUB_CURL
chmod +x "${scratch}/bin/curl"

state="${scratch}/run-1/fixtures.json"
env_file="${scratch}/run-1/fixtures.env"
"${script_dir}/fixtures.sh" prepare \
    --server polaris.test \
    --namespace test-ns \
    --state "${state}" \
    --env-file "${env_file}" \
    --run-id run-1 \
    --console-port 8090 \
    --skill-name gan-e2e-run-1-shared-skill \
    --skill-version 1.0.0 \
    --timeout 5 > "${scratch}/prepare-1.log"
[[ "$(cat "${scratch}/create-count")" == "1" ]]
[[ "$(cat "${scratch}/publish-count")" == "1" ]]
grep -Fq 'POLARIS_SKILL_NAME=gan-e2e-run-1-shared-skill' "${env_file}"
grep -Fq 'POLARIS_SKILL_VERSION=1.0.0' "${env_file}"
grep -Fq 'POLARIS_SKILL_MARKER=marker-run-1' "${env_file}"
jq -e '.created.skill.ready == true' "${state}" >/dev/null

# A second prepare with the same run reuses the active published Skill.
"${script_dir}/fixtures.sh" prepare \
    --server polaris.test \
    --namespace test-ns \
    --state "${state}" \
    --env-file "${env_file}" \
    --run-id run-1 \
    --console-port 8090 \
    --skill-name gan-e2e-run-1-shared-skill \
    --skill-version 1.0.0 \
    --timeout 5 > "${scratch}/prepare-2.log"
[[ "$(cat "${scratch}/create-count")" == "1" ]]
[[ "$(cat "${scratch}/publish-count")" == "1" ]]

# Cleanup deletes only the owned shared Skill.
"${script_dir}/fixtures.sh" cleanup --state "${state}" > "${scratch}/cleanup.log"
[[ ! -e "${scratch}/remote-skills/test-ns__gan-e2e-run-1-shared-skill.json" ]]
grep -Fxq 'test-ns/gan-e2e-run-1-shared-skill' "${scratch}/deletions"

# External POLARIS_SKILL_NAME is reused and never deleted.
jq -n '{
    namespace: "test-ns",
    name: "external-skill",
    versionInfo: {activeVersion: "2.0.0"}
}' > "${scratch}/remote-skills/test-ns__external-skill.json"
external_state="${scratch}/run-2/fixtures.json"
external_env="${scratch}/run-2/fixtures.env"
POLARIS_SKILL_NAME=external-skill \
    POLARIS_SKILL_VERSION=2.0.0 \
    "${script_dir}/fixtures.sh" prepare \
    --server polaris.test \
    --namespace test-ns \
    --state "${external_state}" \
    --env-file "${external_env}" \
    --run-id run-2 \
    --console-port 8090 \
    --timeout 5 > "${scratch}/prepare-external.log"
[[ "$(cat "${scratch}/create-count")" == "1" ]]
jq -e '.external | index("POLARIS_SKILL_NAME") != null' "${external_state}" >/dev/null
"${script_dir}/fixtures.sh" cleanup --state "${external_state}" > "${scratch}/cleanup-external.log"
[[ -f "${scratch}/remote-skills/test-ns__external-skill.json" ]]

echo "[OK] shared Skill prepare, reuse, external reuse and cleanup verified"
