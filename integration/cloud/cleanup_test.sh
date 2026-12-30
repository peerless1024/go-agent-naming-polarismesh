#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
scratch="$(mktemp -d "${TMPDIR:-/tmp}/integration-cleanup.XXXXXX")"
sleep_pid=""
cleanup() {
    if [[ -n "${sleep_pid}" ]] && kill -0 "${sleep_pid}" 2>/dev/null; then
        kill "${sleep_pid}" 2>/dev/null || true
        wait "${sleep_pid}" 2>/dev/null || true
    fi
    rm -rf "${scratch}"
}
trap cleanup EXIT

export STUB_ROOT="${scratch}"
export POLARIS_E2E_LOG_DIR="${scratch}/logs"
export POLARIS_E2E_RETAINED_DIR="${scratch}/retained"
export POLARIS_E2E_NAMESPACE="test-ns"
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
namespace=""
name=""
while [[ $# -gt 0 ]]; do
    case "$1" in
        -X) method="$2"; shift 2 ;;
        -d) shift 2 ;;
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
remote_skill="${STUB_ROOT}/remote-skills/${namespace}__${name}.json"
case "${method}:${path}" in
    GET:/skill/v1/skills)
        if [[ -f "${remote_skill}" ]]; then
            jq -c '{code:200000, resource:.}' "${remote_skill}"
        else
            printf '{"code":400202,"info":"not found"}\n'
        fi
        ;;
    DELETE:/skill/v1/skills)
        if [[ -f "${remote_skill}" ]]; then
            rm -f "${remote_skill}"
            printf 'skill:%s/%s\n' "${namespace}" "${name}" >> "${STUB_ROOT}/deletions"
            printf '{"code":200000}\n'
        else
            printf '{"code":400202,"info":"not found"}\n'
        fi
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
        printf 'unexpected request: %s %s\n' "${method}" "${url}" >&2
        exit 1
        ;;
esac
STUB_CURL
chmod +x "${scratch}/bin/curl"

write_fixture_state() {
    local run_id="$1"
    local skill="$2"
    local state="${POLARIS_E2E_LOG_DIR}/${run_id}/fixtures.json"
    mkdir -p "$(dirname "${state}")"
    jq -n \
        --arg server "polaris.test" \
        --arg namespace "${POLARIS_E2E_NAMESPACE}" \
        --arg run_id "${run_id}" \
        --arg skill "${skill}" \
        '{
            version: 1,
            server: $server,
            namespace: $namespace,
            console: "http://polaris.test:8090",
            skill_address: "polaris.test:8094",
            run_id: $run_id,
            fixture_id: $skill,
            owner: "trpc-agent-naming-polarismesh-e2e",
            external: [],
            created: {
                skill: {
                    namespace: $namespace,
                    name: $skill,
                    version: "1.0.0",
                    ready: true
                }
            }
        }' > "${state}"
    printf '%s\n' "${state}"
}

write_remote_skill() {
    local skill="$1"
    local run_id="$2"
    jq -n \
        --arg namespace "${POLARIS_E2E_NAMESPACE}" \
        --arg skill "${skill}" \
        --arg run_id "${run_id}" \
        '{
            namespace: $namespace,
            name: $skill,
            ext: {
                "examples.owner": "trpc-agent-naming-polarismesh-e2e",
                "examples.run.id": $run_id,
                "examples.fixture.id": $skill
            },
            versionInfo: {activeVersion: "1.0.0"}
        }' > "${STUB_ROOT}/remote-skills/${POLARIS_E2E_NAMESPACE}__${skill}.json"
}

# Succeeded cleanup: no --run-id, auto-discovered shared fixture and process.
run_id="retained-01"
skill="gan-e2e-${run_id}-shared-skill"
state="$(write_fixture_state "${run_id}" "${skill}")"
write_remote_skill "${skill}" "${run_id}"
mkdir -p "${POLARIS_E2E_RETAINED_DIR}/${run_id}"
sleep 60 &
sleep_pid=$!
sleep 0.1
start_time="$(ps -p "${sleep_pid}" -o lstart= | xargs)"
command_line="$(ps -p "${sleep_pid}" -o command= | xargs)"
{
    printf 'label\tpid\tlog\ttest\tstart\tcommand\n'
    printf 'nohup.%s.sleep\t%s\t%s\tretained\t%s\t%s\n' \
        "${run_id}" "${sleep_pid}" "${scratch}/sleep.log" "${start_time}" "${command_line}"
} > "${POLARIS_E2E_RETAINED_DIR}/${run_id}/manifest.tsv"

bash "${script_dir}/cleanup.sh" \
    --delete-services --dry-run --force \
    --polaris-server polaris.test --polaris-http-port 8090 > "${scratch}/dry-run.log"
kill -0 "${sleep_pid}"
[[ -f "${state}" ]]
[[ -f "${STUB_ROOT}/remote-skills/${POLARIS_E2E_NAMESPACE}__${skill}.json" ]]
[[ ! -f "${STUB_ROOT}/deletions" ]]
grep -Fq "would delete Skill" "${scratch}/dry-run.log"
grep -Fq "dry-run" "${scratch}/dry-run.log"

bash "${script_dir}/cleanup.sh" \
    --delete-services --force \
    --polaris-server polaris.test --polaris-http-port 8090 > "${scratch}/cleanup.log"
if kill -0 "${sleep_pid}" 2>/dev/null; then
    echo "retained process still alive after cleanup: ${sleep_pid}" >&2
    exit 1
fi
wait "${sleep_pid}" 2>/dev/null || true
sleep_pid=""
[[ ! -e "${STUB_ROOT}/remote-skills/${POLARIS_E2E_NAMESPACE}__${skill}.json" ]]
grep -Fxq "skill:${POLARIS_E2E_NAMESPACE}/${skill}" "${STUB_ROOT}/deletions"

# Ownership mismatch: state exists, remote metadata says another run.
run_id="retained-02"
skill="gan-e2e-${run_id}-shared-skill"
state="$(write_fixture_state "${run_id}" "${skill}")"
write_remote_skill "${skill}" "someone-else"
if bash "${script_dir}/cleanup.sh" \
    --run-id "${run_id}" --delete-services --force \
    --polaris-server polaris.test --polaris-http-port 8090 > "${scratch}/mismatch.log" 2>&1; then
    echo "cleanup unexpectedly accepted a shared Skill owned by another run" >&2
    exit 1
fi
[[ -f "${state}" ]]
[[ -f "${STUB_ROOT}/remote-skills/${POLARIS_E2E_NAMESPACE}__${skill}.json" ]]
! grep -Fxq "skill:${POLARIS_E2E_NAMESPACE}/${skill}" "${STUB_ROOT}/deletions"
grep -Fq "refuse to delete unowned Skill" "${scratch}/mismatch.log"

echo "[OK] retained process, shared fixture ownership and cleanup verified"
