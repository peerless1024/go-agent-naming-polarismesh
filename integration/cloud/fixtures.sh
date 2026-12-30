#!/usr/bin/env bash
# Prepare or clean up the shared Skill fixture for cloud E2E runs.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${SCRIPT_DIR}/lib.sh"

OWNER="trpc-agent-naming-polarismesh-e2e"
OWNER_KEY="examples.owner"
RUN_ID_KEY="examples.run.id"
FIXTURE_ID_KEY="examples.fixture.id"

usage() {
    cat <<'EOF'
Usage:
  ./fixtures.sh prepare --server HOST --namespace NS --state FILE [options]
  ./fixtures.sh cleanup --state FILE [--dry-run]

prepare ensures one shared published Skill exists and writes
POLARIS_SKILL_NAME, POLARIS_SKILL_VERSION and (for created fixtures)
POLARIS_SKILL_MARKER to --env-file.

If POLARIS_SKILL_NAME is pre-set, the existing Skill is reused and never
deleted. Otherwise one shared Skill is created per run and recorded in the
state file for ownership-checked cleanup.

prepare options:
  --server HOST          Polaris host without scheme or port
  --namespace NS         E2E namespace
  --state FILE           fixture ownership state JSON
  --env-file FILE        file receiving POLARIS_SKILL_* values
  --run-id ID            run identifier (default: timestamp + PID)
  --console-port PORT    Console HTTP port (default: 8090)
  --skill-port PORT      Skill gRPC port recorded in state (default: 8094)
  --skill-name NAME      managed Skill name (default: gan-e2e-<run>-shared-skill)
  --skill-version VER    Skill version (default: 1.0.0)
  --marker TEXT          marker embedded in the managed Skill body
  --timeout SECONDS      visibility timeout (default: 60)

cleanup options:
  --state FILE           fixture ownership state JSON
  --dry-run              print the planned Skill deletion without deleting
EOF
}

die() {
    cloud_die "$*"
}

require_value() {
    local option="$1"
    local value="${2:-}"
    [[ -n "${value}" ]] || die "${option} requires a value"
}

console_token() {
    printf '%s' "${POLARIS_CONSOLE_TOKEN:-${POLARIS_TOKEN:-}}"
}

console_curl() {
    local method="$1"
    local path="$2"
    local payload="${3:-}"
    local token
    token="$(console_token)"
    local args=(-sS --max-time 20 -X "${method}" -H "Content-Type: application/json")
    if [[ -n "${token}" ]]; then
        args+=(-H "X-Polaris-Token: ${token}")
    fi
    if [[ -n "${payload}" ]]; then
        args+=(-d "${payload}")
    fi
    curl "${args[@]}" "${CONSOLE}${path}"
}

ensure_namespace() {
    local payload response code
    payload="$(jq -n --arg name "${NAMESPACE}" --arg owner "${OWNER}" \
        '[{name: $name, comment: ("shared fixture namespace for " + $owner)}]')"
    response="$(console_curl POST /naming/v1/namespaces "${payload}")"
    code="$(jq -r '.code // 0' <<<"${response}")"
    if [[ "${code}" != "200000" && "${code}" != "400201" ]]; then
        die "ensure namespace ${NAMESPACE} failed: ${response}"
    fi
}

query_skill() {
    local namespace="$1"
    local name="$2"
    local version="${3:-}"
    local token
    token="$(console_token)"
    local args=(-sS --max-time 20 -G)
    if [[ -n "${token}" ]]; then
        args+=(-H "X-Polaris-Token: ${token}")
    fi
    args+=(
        --data-urlencode "namespace=${namespace}"
        --data-urlencode "name=${name}"
    )
    if [[ -n "${version}" ]]; then
        args+=(--data-urlencode "version=${version}")
    fi
    curl "${args[@]}" "${CONSOLE}/skill/v1/skills"
}

skill_active_version() {
    jq -r '.resource.versionInfo.activeVersion // .resource.version_info.active_version // ""' <<<"$1"
}

skill_owned_by_run() {
    local response="$1"
    local namespace="$2"
    local name="$3"
    local run_id="$4"
    jq -e \
        --arg namespace "${namespace}" \
        --arg name "${name}" \
        --arg owner "${OWNER}" \
        --arg run_id "${run_id}" \
        --arg fixture_id "${name}" '
        .code == 200000 and
        .resource != null and
        .resource.namespace == $namespace and
        .resource.name == $name and
        .resource.ext["examples.owner"] == $owner and
        .resource.ext["examples.run.id"] == $run_id and
        .resource.ext["examples.fixture.id"] == $fixture_id
    ' >/dev/null 2>&1 <<<"${response}"
}

write_atomic() {
    local path="$1"
    local content="$2"
    mkdir -p "$(dirname "${path}")"
    local temporary="${path}.tmp"
    printf '%s\n' "${content}" > "${temporary}"
    mv -f "${temporary}" "${path}"
}

write_env_file() {
    local path="$1"
    local name="$2"
    local version="$3"
    local marker="${4:-}"
    [[ -n "${path}" ]] || return 0
    mkdir -p "$(dirname "${path}")"
    local temporary="${path}.tmp"
    {
        printf 'POLARIS_SKILL_NAME=%s\n' "${name}"
        printf 'POLARIS_SKILL_VERSION=%s\n' "${version}"
        if [[ -n "${marker}" ]]; then
            printf 'POLARIS_SKILL_MARKER=%s\n' "${marker}"
        fi
    } > "${temporary}"
    mv -f "${temporary}" "${path}"
}

write_external_state() {
    local name="$1"
    local version="$2"
    local marker="${3:-}"
    local state
    state="$(jq -n \
        --arg server "${SERVER}" \
        --arg namespace "${NAMESPACE}" \
        --arg console "${CONSOLE}" \
        --arg skill_address "${SERVER}:${SKILL_PORT}" \
        --arg run_id "${RUN_ID}" \
        --arg fixture_id "${FIXTURE_ID}" \
        --arg owner "${OWNER}" \
        --arg name "${name}" \
        --arg version "${version}" \
        --arg marker "${marker}" '
        {
            version: 1,
            server: $server,
            namespace: $namespace,
            console: $console,
            skill_address: $skill_address,
            run_id: $run_id,
            fixture_id: $fixture_id,
            owner: $owner,
            external: ["POLARIS_SKILL_NAME"],
            created: {},
            effective_env: (
                {POLARIS_SKILL_NAME: $name, POLARIS_SKILL_VERSION: $version}
                + (if $marker == "" then {} else {POLARIS_SKILL_MARKER: $marker} end)
            )
        }')"
    write_atomic "${STATE}" "${state}"
}

write_created_state() {
    local name="$1"
    local version="$2"
    local marker="$3"
    local ready="$4"
    local state
    state="$(jq -n \
        --arg server "${SERVER}" \
        --arg namespace "${NAMESPACE}" \
        --arg console "${CONSOLE}" \
        --arg skill_address "${SERVER}:${SKILL_PORT}" \
        --arg run_id "${RUN_ID}" \
        --arg fixture_id "${FIXTURE_ID}" \
        --arg owner "${OWNER}" \
        --arg name "${name}" \
        --arg version "${version}" \
        --arg marker "${marker}" \
        --argjson ready "${ready}" '
        {
            version: 1,
            server: $server,
            namespace: $namespace,
            console: $console,
            skill_address: $skill_address,
            run_id: $run_id,
            fixture_id: $fixture_id,
            owner: $owner,
            external: [],
            created: {
                skill: {
                    namespace: $namespace,
                    name: $name,
                    version: $version,
                    ready: $ready
                }
            },
            effective_env: {
                POLARIS_SKILL_NAME: $name,
                POLARIS_SKILL_VERSION: $version,
                POLARIS_SKILL_MARKER: $marker
            }
        }')"
    write_atomic "${STATE}" "${state}"
}

wait_for_visible() {
    local namespace="$1"
    local name="$2"
    local version="$3"
    local deadline=$((SECONDS + TIMEOUT))
    local response code
    while ((SECONDS < deadline)); do
        response="$(query_skill "${namespace}" "${name}" "${version}")"
        code="$(jq -r '.code // 0' <<<"${response}")"
        case "${code}" in
            200000)
                if ! skill_owned_by_run "${response}" "${namespace}" "${name}" "${RUN_ID}"; then
                    die "existing Skill ${namespace}/${name} is not owned by run ${RUN_ID}: ${response}"
                fi
                printf '%s' "${response}"
                return 0
                ;;
            400202) ;;
            *)
                die "querying Skill ${namespace}/${name} failed: ${response}"
                ;;
        esac
        sleep 0.25
    done
    die "Skill ${namespace}/${name} was not visible within ${TIMEOUT}s"
}

wait_for_active_version() {
    local namespace="$1"
    local name="$2"
    local version="$3"
    local deadline=$((SECONDS + TIMEOUT))
    local response active
    while ((SECONDS < deadline)); do
        response="$(query_skill "${namespace}" "${name}" "${version}")"
        if [[ "$(jq -r '.code // 0' <<<"${response}")" == "200000" ]]; then
            if ! skill_owned_by_run "${response}" "${namespace}" "${name}" "${RUN_ID}"; then
                die "existing Skill ${namespace}/${name} is not owned by run ${RUN_ID}: ${response}"
            fi
            active="$(skill_active_version "${response}")"
            if [[ "${active}" == "${version}" ]]; then
                return 0
            fi
        fi
        sleep 0.25
    done
    die "Skill ${namespace}/${name}@${version} was not published within ${TIMEOUT}s"
}

prepare() {
    shift
    SERVER=""
    NAMESPACE=""
    STATE=""
    ENV_FILE=""
    RUN_ID=""
    CONSOLE_PORT="8090"
    SKILL_PORT="8094"
    SKILL_NAME=""
    SKILL_VERSION="1.0.0"
    TIMEOUT="60"
    MARKER=""

    while (($# > 0)); do
        case "$1" in
            --server) require_value "$1" "${2:-}"; SERVER="$2"; shift 2 ;;
            --server=*) SERVER="${1#*=}"; shift ;;
            --namespace) require_value "$1" "${2:-}"; NAMESPACE="$2"; shift 2 ;;
            --namespace=*) NAMESPACE="${1#*=}"; shift ;;
            --state) require_value "$1" "${2:-}"; STATE="$2"; shift 2 ;;
            --state=*) STATE="${1#*=}"; shift ;;
            --env-file) require_value "$1" "${2:-}"; ENV_FILE="$2"; shift 2 ;;
            --env-file=*) ENV_FILE="${1#*=}"; shift ;;
            --run-id) require_value "$1" "${2:-}"; RUN_ID="$2"; shift 2 ;;
            --run-id=*) RUN_ID="${1#*=}"; shift ;;
            --console-port) require_value "$1" "${2:-}"; CONSOLE_PORT="$2"; shift 2 ;;
            --console-port=*) CONSOLE_PORT="${1#*=}"; shift ;;
            --skill-port) require_value "$1" "${2:-}"; SKILL_PORT="$2"; shift 2 ;;
            --skill-port=*) SKILL_PORT="${1#*=}"; shift ;;
            --skill-name) require_value "$1" "${2:-}"; SKILL_NAME="$2"; shift 2 ;;
            --skill-name=*) SKILL_NAME="${1#*=}"; shift ;;
            --skill-version) require_value "$1" "${2:-}"; SKILL_VERSION="$2"; shift 2 ;;
            --skill-version=*) SKILL_VERSION="${1#*=}"; shift ;;
            --marker) require_value "$1" "${2:-}"; MARKER="$2"; shift 2 ;;
            --marker=*) MARKER="${1#*=}"; shift ;;
            --timeout) require_value "$1" "${2:-}"; TIMEOUT="$2"; shift 2 ;;
            --timeout=*) TIMEOUT="${1#*=}"; shift ;;
            -h|--help) usage; exit 0 ;;
            *) die "unknown prepare option: $1" ;;
        esac
    done

    [[ -n "${SERVER}" ]] || die "--server is required"
    [[ "${SERVER}" != *://* && "${SERVER}" != *:* ]] ||
        die "--server must be a host or IP without scheme and port"
    [[ -n "${NAMESPACE}" ]] || die "--namespace is required"
    [[ -n "${STATE}" ]] || die "--state is required"
    [[ "${CONSOLE_PORT}" =~ ^[0-9]+$ ]] || die "invalid Console port: ${CONSOLE_PORT}"
    [[ "${SKILL_PORT}" =~ ^[0-9]+$ ]] || die "invalid Skill port: ${SKILL_PORT}"
    [[ "${TIMEOUT}" =~ ^[1-9][0-9]*$ ]] || die "timeout must be a positive integer"
    if [[ -z "${RUN_ID}" ]]; then
        RUN_ID="$(date '+%Y%m%d-%H%M%S')-$$"
    fi
    [[ "${RUN_ID}" =~ ^[A-Za-z0-9._-]+$ ]] || die "invalid run ID: ${RUN_ID}"
    [[ -n "${SKILL_VERSION}" ]] || die "--skill-version must not be empty"
    local external_name="${POLARIS_SKILL_NAME:-}"
    local external_version="${POLARIS_SKILL_VERSION:-}"
    local external_marker="${POLARIS_SKILL_MARKER:-}"
    if [[ -z "${SKILL_NAME}" ]]; then
        SKILL_NAME="gan-e2e-${RUN_ID}-shared-skill"
    fi
    if [[ -z "${MARKER}" ]]; then
        MARKER="marker-${RUN_ID}"
    fi
    FIXTURE_ID="${SKILL_NAME}"
    CONSOLE="http://${SERVER}:${CONSOLE_PORT}"
    ensure_namespace

    if [[ -n "${external_name}" ]]; then
        local response code active hint
        if [[ -n "${external_version}" ]]; then
            hint="${external_version}"
        fi
        response="$(query_skill "${NAMESPACE}" "${external_name}" "${external_version}")"
        code="$(jq -r '.code // 0' <<<"${response}")"
        [[ "${code}" == "200000" ]] ||
            die "external Skill ${NAMESPACE}/${external_name} is not published: ${response}"
        if ! jq -e --arg ns "${NAMESPACE}" --arg name "${external_name}" '
            .resource != null and .resource.namespace == $ns and .resource.name == $name
        ' >/dev/null 2>&1 <<<"${response}"; then
            die "external Skill ${NAMESPACE}/${external_name} identity mismatch: ${response}"
        fi
        active="$(skill_active_version "${response}")"
        [[ -n "${active}" ]] || die "external Skill ${NAMESPACE}/${external_name} has no active version"
        if [[ -n "${external_version}" && "${active}" != "${external_version}" ]]; then
            die "external Skill ${NAMESPACE}/${external_name} active version is ${active}, want ${external_version}"
        fi
        write_external_state "${external_name}" "${active}" "${external_marker}"
        write_env_file "${ENV_FILE}" "${external_name}" "${active}" "${external_marker}"
        printf '[fixtures] reusing external Skill %s/%s@%s\n' \
            "${NAMESPACE}" "${external_name}" "${active}"
        return 0
    fi

    write_created_state "${SKILL_NAME}" "${SKILL_VERSION}" "${MARKER}" false
    local response code active existing_published=false
    response="$(query_skill "${NAMESPACE}" "${SKILL_NAME}" "${SKILL_VERSION}")"
    code="$(jq -r '.code // 0' <<<"${response}")"
    case "${code}" in
        200000)
            skill_owned_by_run "${response}" "${NAMESPACE}" "${SKILL_NAME}" "${RUN_ID}" ||
                die "existing Skill ${NAMESPACE}/${SKILL_NAME} is not owned by this run"
            if [[ "$(skill_active_version "${response}")" == "${SKILL_VERSION}" ]]; then
                existing_published=true
            fi
            ;;
        400202)
            local skill_md reference_md skill_b64 reference_b64 payload
            skill_md="$(cat <<EOF
---
name: ${SKILL_NAME}
description: Shared Polaris integration Skill reused by cloud E2E cases
---

# Shared Integration Skill

When asked for the integration mark, answer exactly:

POLARIS_SKILL_MARKER=${MARKER}
EOF
)"
            reference_md="reference file from the shared Polaris Skill package for run ${RUN_ID}"$'\n'
            skill_b64="$(printf '%s' "${skill_md}" | base64 | tr -d '\n')"
            reference_b64="$(printf '%s' "${reference_md}" | base64 | tr -d '\n')"
            payload="$(jq -n \
                --arg namespace "${NAMESPACE}" \
                --arg name "${SKILL_NAME}" \
                --arg version "${SKILL_VERSION}" \
                --arg owner "${OWNER}" \
                --arg run_id "${RUN_ID}" \
                --arg fixture_id "${FIXTURE_ID}" \
                --arg skill_md "${skill_b64}" \
                --arg reference_md "${reference_b64}" '
                {
                    namespace: $namespace,
                    name: $name,
                    version: $version,
                    description: "Shared Polaris integration Skill for real E2E",
                    scope: "PRIVATE",
                    author: $owner,
                    tags: ["trpc-agent-go", "e2e", "shared-skill"],
                    ext: {
                        "examples.owner": $owner,
                        "examples.run.id": $run_id,
                        "examples.fixture.id": $fixture_id
                    },
                    files: [
                        {path: "SKILL.md", contentType: "text", content: $skill_md},
                        {path: "references/data.md", contentType: "text", content: $reference_md}
                    ]
                }')"
            response="$(console_curl POST /skill/v1/skills "${payload}")"
            code="$(jq -r '.code // 0' <<<"${response}")"
            if [[ "${code}" != "200000" && "${code}" != "400201" ]]; then
                response="$(query_skill "${NAMESPACE}" "${SKILL_NAME}" "${SKILL_VERSION}")"
                [[ "$(jq -r '.code // 0' <<<"${response}")" == "200000" ]] ||
                    die "create shared Skill failed: ${response}"
                skill_owned_by_run "${response}" "${NAMESPACE}" "${SKILL_NAME}" "${RUN_ID}" ||
                    die "created shared Skill is not owned by this run: ${response}"
            fi
            ;;
        *)
            die "querying shared Skill ${NAMESPACE}/${SKILL_NAME} failed: ${response}"
            ;;
    esac

    response="$(wait_for_visible "${NAMESPACE}" "${SKILL_NAME}" "${SKILL_VERSION}")"
    if [[ "${existing_published}" != "true" ]]; then
        sleep 1.2
        payload="$(jq -n \
            --arg namespace "${NAMESPACE}" \
            --arg name "${SKILL_NAME}" \
            --arg version "${SKILL_VERSION}" '
            {
                namespace: $namespace,
                name: $name,
                version: $version,
                comment: "shared cloud integration fixture"
            }')"
        response="$(console_curl PUT /skill/v1/skills/publish "${payload}")"
        code="$(jq -r '.code // 0' <<<"${response}")"
        if [[ "${code}" != "200000" && "${code}" != "200002" ]]; then
            local current
            current="$(query_skill "${NAMESPACE}" "${SKILL_NAME}" "${SKILL_VERSION}")"
            if [[ "$(jq -r '.code // 0' <<<"${current}")" != "200000" ||
                "$(skill_active_version "${current}")" != "${SKILL_VERSION}" ]]; then
                die "publish shared Skill failed: ${response}"
            fi
            skill_owned_by_run "${current}" "${NAMESPACE}" "${SKILL_NAME}" "${RUN_ID}" ||
                die "published shared Skill is not owned by this run: ${current}"
        fi
        wait_for_active_version "${NAMESPACE}" "${SKILL_NAME}" "${SKILL_VERSION}"
    fi
    write_created_state "${SKILL_NAME}" "${SKILL_VERSION}" "${MARKER}" true
    write_env_file "${ENV_FILE}" "${SKILL_NAME}" "${SKILL_VERSION}" "${MARKER}"
    printf '[fixtures] shared Skill ready: %s/%s@%s (marker=%s)\n' \
        "${NAMESPACE}" "${SKILL_NAME}" "${SKILL_VERSION}" "${MARKER}"
}

cleanup() {
    shift
    STATE=""
    DRY_RUN=false
    while (($# > 0)); do
        case "$1" in
            --state) require_value "$1" "${2:-}"; STATE="$2"; shift 2 ;;
            --state=*) STATE="${1#*=}"; shift ;;
            --dry-run) DRY_RUN=true; shift ;;
            -h|--help) usage; exit 0 ;;
            *) die "unknown cleanup option: $1" ;;
        esac
    done
    [[ -n "${STATE}" ]] || die "--state is required"
    if [[ ! -f "${STATE}" ]]; then
        printf '[fixtures] no state file: %s\n' "${STATE}"
        return 0
    fi
    if ! jq -e 'type == "object" and .version == 1' "${STATE}" >/dev/null 2>&1; then
        die "invalid fixture state: ${STATE}"
    fi
    local external
    external="$(jq -r '(.external // []) | index("POLARIS_SKILL_NAME") // -1' "${STATE}")"
    if [[ "${external}" != "-1" ]]; then
        printf '[fixtures] external Skill is reused and never deleted\n'
        return 0
    fi
    local namespace name version server console run_id fixture_id owner
    namespace="$(jq -r '.namespace // ""' "${STATE}")"
    name="$(jq -r '.created.skill.name // ""' "${STATE}")"
    version="$(jq -r '.created.skill.version // ""' "${STATE}")"
    server="$(jq -r '.server // ""' "${STATE}")"
    console="$(jq -r '.console // ""' "${STATE}")"
    run_id="$(jq -r '.run_id // ""' "${STATE}")"
    fixture_id="$(jq -r '.fixture_id // ""' "${STATE}")"
    owner="$(jq -r '.owner // ""' "${STATE}")"
    [[ -n "${namespace}" && -n "${name}" && -n "${version}" && -n "${server}" ]] ||
        die "fixture state is missing Skill identity: ${STATE}"
    if [[ -z "${console}" ]]; then
        console="http://${server}:${POLARIS_HTTP_PORT:-8090}"
    fi
    CONSOLE="${console}"
    local response code active
    response="$(query_skill "${namespace}" "${name}" "${version}")"
    code="$(jq -r '.code // 0' <<<"${response}")"
    if [[ "${code}" == "400202" ]]; then
        printf '[fixtures] Skill already absent: %s/%s\n' "${namespace}" "${name}"
        return 0
    fi
    [[ "${code}" == "200000" ]] ||
        die "querying Skill ${namespace}/${name} failed: ${response}"
    if ! jq -e \
        --arg namespace "${namespace}" \
        --arg name "${name}" \
        --arg owner "${OWNER}" \
        --arg run_id "${run_id}" \
        --arg fixture_id "${fixture_id}" \
        --arg version "${version}" '
        .resource != null and
        .resource.namespace == $namespace and
        .resource.name == $name and
        .resource.ext["examples.owner"] == $owner and
        .resource.ext["examples.run.id"] == $run_id and
        .resource.ext["examples.fixture.id"] == $fixture_id and
        ((.resource.versionInfo.activeVersion // .resource.version_info.active_version // "") == $version)
    ' >/dev/null 2>&1 <<<"${response}"; then
        die "refuse to delete unowned Skill ${namespace}/${name}: ${response}"
    fi
    if [[ "${DRY_RUN}" == "true" ]]; then
        printf '[fixtures] would delete Skill: %s/%s@%s\n' "${namespace}" "${name}" "${version}"
        return 0
    fi
    local token
    token="$(console_token)"
    local delete_args=(
        -sS --max-time 20 -X DELETE
        -H "Content-Type: application/json"
        -G
        --data-urlencode "namespace=${namespace}"
        --data-urlencode "name=${name}"
    )
    if [[ -n "${token}" ]]; then
        delete_args+=(-H "X-Polaris-Token: ${token}")
    fi
    response="$(curl "${delete_args[@]}" "${CONSOLE}/skill/v1/skills")"
    code="$(jq -r '.code // 0' <<<"${response}")"
    if [[ "${code}" != "200000" && "${code}" != "200002" && "${code}" != "400202" ]]; then
        die "delete Skill ${namespace}/${name} failed: ${response}"
    fi
    printf '[fixtures] deleted shared Skill: %s/%s@%s\n' "${namespace}" "${name}" "${version}"
}

if (($# == 0)); then
    usage
    exit 1
fi
command="$1"
case "${command}" in
    prepare)
        prepare "$@"
        ;;
    cleanup)
        cleanup "$@"
        ;;
    -h|--help)
        usage
        ;;
    *)
        die "unknown command: ${command}"
        ;;
esac
