#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${script_dir}/lib.sh"

scratch="$(mktemp -d "${TMPDIR:-/tmp}/monitoring-cleanup.XXXXXX")"
trap 'rm -rf "${scratch}"' EXIT
export LOG_BASE="${scratch}/runs"
NAMESPACE=regression
POLARIS_SERVER=unused.test
mkdir -p "${LOG_BASE}"
export STUB_ROOT="${scratch}"
mkdir -p "${STUB_ROOT}/remote" "${STUB_ROOT}/bin"
cat > "${STUB_ROOT}/bin/curl" <<'STUB_CURL'
#!/usr/bin/env bash
set -euo pipefail
method=GET
url=""
payload=""
service=""
while [[ $# -gt 0 ]]; do
    case "$1" in
        -X) method="$2"; shift 2 ;;
        -d) payload="$2"; shift 2 ;;
        -H|--max-time) shift 2 ;;
        --data-urlencode)
            case "$2" in name=*|service=*) service="${2#*=}" ;; esac
            shift 2 ;;
        http://*) url="$1"; shift ;;
        *) shift ;;
    esac
done
case "${method}:${url#http://unused.test:8090}" in
    POST:/naming/v1/namespaces) printf '{"code":200000}' ;;
    POST:/naming/v1/services)
        service="$(jq -r '.[0].name' <<<"${payload}")"
        if [[ -e "${STUB_ROOT}/remote/${service}" ]]; then
            printf '{"code":400201}'
        else
            jq -c '.[0]' <<<"${payload}" > "${STUB_ROOT}/remote/${service}"
            printf '{"code":200000}'
        fi
        ;;
    GET:/naming/v1/services*)
        [[ "${url}" != *'name='* ]] || service="${url##*name=}"
        if [[ -e "${STUB_ROOT}/remote/${service}" ]]; then
            jq -c '{code:200000, services:[.]}' "${STUB_ROOT}/remote/${service}"
        else
            printf '{"code":200000,"services":[]}'
        fi
        ;;
    GET:/naming/v1/instances) printf '{"code":200000,"instances":[]}' ;;
    GET:/naming/v1/service/contracts)
        jq -cn --arg service "${service}" '{
            code:200000,
            data:[
                {namespace:"regression",service:$service,id:"ours",name:"mcp",protocol:"mcp-streamable-http",version:"1.0.0+this-run"},
                {namespace:"regression",service:$service,id:"other-contract",name:"mcp",protocol:"mcp-streamable-http",version:"1.0.0"}
            ]
        }'
        ;;
    POST:/naming/v1/service/contracts/delete)
        jq -e 'length == 1 and .[0].id == "ours"' <<<"${payload}" >/dev/null
        printf 'contract:%s\n' "$(jq -r '.[0].service' <<<"${payload}")" >> "${STUB_ROOT}/deletions"
        printf '{"code":200000}'
        ;;
    POST:/naming/v1/services/delete)
        service="$(jq -r '.[0].name' <<<"${payload}")"
        printf 'service:%s\n' "${service}" >> "${STUB_ROOT}/deletions"
        rm "${STUB_ROOT}/remote/${service}"
        if [[ "${service}" == "replaced-agent" ]]; then
            jq -cn --arg service "${service}" '{name:$service,metadata:{"examples.monitoring_run":"replacement"}}' \
                > "${STUB_ROOT}/remote/${service}"
            exit 1
        fi
        printf '{"code":200000}'
        ;;
    *) printf 'unexpected request %s %s\n' "${method}" "${url}" >&2; exit 1 ;;
esac
STUB_CURL
chmod +x "${STUB_ROOT}/bin/curl"
export PATH="${STUB_ROOT}/bin:${PATH}"

prepare_run() {
    RUN_ID="$1"
    MONITORING_MODE="$2"
    AGENT_SERVICE="$3"
    MCP_SERVICE="$4"
    RUN_OWNER="regression:${RUN_ID}"
    MCP_CONTRACT_VERSION="1.0.0+this-run"
    RUN_DIR="${LOG_BASE}/${RUN_ID}-${MONITORING_MODE}"
    STATE_FILE="${RUN_DIR}/state.env"
    mkdir "${RUN_DIR}"
    write_state
}

printf '{"name":"shared","service_type":"SERVICE_TYPE_MCP_SERVER","metadata":{}}' > "${STUB_ROOT}/remote/shared"
if (
    prepare_run rejected push shared uncreated
    trap on_exit EXIT
    ensure_remote_resources
); then
    echo "an unowned service was reused" >&2
    exit 1
fi
[[ ! -e "${STUB_ROOT}/deletions" && -f "${STUB_ROOT}/remote/shared" ]]

if (
    prepare_run partial push temporary-agent shared
    trap on_exit EXIT
    ensure_remote_resources
); then
    echo "a partially created run unexpectedly succeeded" >&2
    exit 1
fi
[[ "$(cat "${STUB_ROOT}/deletions")" == service:temporary-agent ]]
[[ -f "${STUB_ROOT}/remote/shared" ]]

(
    prepare_run first push persistent-agent persistent-mcp
    ensure_remote_resources
)
if (
    prepare_run second push persistent-agent persistent-mcp
    trap on_exit EXIT
    ensure_remote_resources
); then
    echo "a second run reused the first run's resources" >&2
    exit 1
fi
bash "${script_dir}/cleanup.sh" --run-id second-push --log-dir "${LOG_BASE}"
[[ "$(cat "${STUB_ROOT}/deletions")" == service:temporary-agent ]]
[[ -f "${STUB_ROOT}/remote/persistent-agent" && -f "${STUB_ROOT}/remote/persistent-mcp" ]]

bash "${script_dir}/cleanup.sh" --run-id first-push --log-dir "${LOG_BASE}" --dry-run
[[ "$(cat "${STUB_ROOT}/deletions")" == service:temporary-agent ]]
bash "${script_dir}/cleanup.sh" --run-id first-push --log-dir "${LOG_BASE}"
expected=$'service:temporary-agent\nservice:persistent-agent\ncontract:persistent-mcp\nservice:persistent-mcp'
[[ "$(cat "${STUB_ROOT}/deletions")" == "${expected}" && -f "${STUB_ROOT}/remote/shared" ]]

(
    prepare_run replaced pull replaced-agent replaced-mcp
    ensure_remote_resources
)
if bash "${script_dir}/cleanup.sh" --run-id replaced-pull --log-dir "${LOG_BASE}"; then
    echo "cleanup did not report that ownership had changed after an ambiguous deletion" >&2
    exit 1
fi
[[ "$(grep -c '^service:replaced-agent$' "${STUB_ROOT}/deletions")" == "1" ]]
jq -e '.metadata["examples.monitoring_run"] == "replacement"' "${STUB_ROOT}/remote/replaced-agent" >/dev/null
[[ ! -e "${STUB_ROOT}/remote/replaced-mcp" ]]
