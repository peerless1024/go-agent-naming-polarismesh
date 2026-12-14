#!/usr/bin/env bash
# Build a self-contained monitoring verification bundle. The cloud host only
# needs bash, curl, jq, and the packaged binaries; Go is not required there.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
DIST_DIR="${SCRIPT_DIR}/.build/dist"
BUNDLE_NAME="go-agent-naming-monitoring"
TARGET="${POLARIS_MONITORING_PACKAGE_TARGET:-linux/amd64}"
OUTPUT=""
GO_BIN="${GO_BIN:-go}"
STAGE_DIR=""

usage() {
    cat <<'EOF'
Usage: ./build-materials.sh [options]

Options:
  -o, --output PATH   Output archive path
      --target OS/ARCH
                     Binary target (default linux/amd64)
      --clean        Remove monitoring/.build/dist and exit
  -h, --help         Show this help

The bundle contains the real Agent provider, MCP server, monitoring caller,
push relay, runners, cleanup, and log packaging scripts. Tokens and runtime addresses are
not included.
EOF
}

die() {
    printf '[FAIL] %s\n' "$*" >&2
    exit 1
}

cleanup() {
    if [[ -n "${STAGE_DIR}" && -d "${STAGE_DIR}" ]]; then
        rm -rf "${STAGE_DIR}"
    fi
}
trap cleanup EXIT

require_bin() {
    command -v "$1" >/dev/null 2>&1 || die "required command not found: $1"
}

sha256() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$1" | awk '{print $1}'
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$1" | awk '{print $1}'
    fi
}

while [[ $# -gt 0 ]]; do
    case "$1" in
        -o|--output)
            [[ $# -ge 2 ]] || die "$1 requires a path"
            OUTPUT="$2"
            shift 2
            ;;
        --output=*)
            OUTPUT="${1#*=}"
            shift
            ;;
        --target)
            [[ $# -ge 2 ]] || die "$1 requires OS/ARCH"
            TARGET="$2"
            shift 2
            ;;
        --target=*)
            TARGET="${1#*=}"
            shift
            ;;
        --clean)
            rm -rf "${DIST_DIR}"
            printf '[package] removed %s\n' "${DIST_DIR}"
            exit 0
            ;;
        -h|--help)
            usage
            exit 0
            ;;
        *)
            die "unknown option: $1"
            ;;
    esac
done

[[ "${TARGET}" =~ ^[A-Za-z0-9_]+/[A-Za-z0-9_]+$ ]] ||
    die "target must use OS/ARCH form, for example linux/amd64"
target_os="${TARGET%%/*}"
target_arch="${TARGET#*/}"

require_bin "${GO_BIN}"
require_bin jq
[[ -f "${REPO_ROOT}/go.mod" ]] || die "missing go.mod"
[[ -f "${REPO_ROOT}/internal/scripts/cleanup_common.sh" ]] ||
    die "missing internal/scripts/cleanup_common.sh"

supported_targets="$("${GO_BIN}" tool dist list)"
if [[ $'\n'"${supported_targets}"$'\n' != *$'\n'"${TARGET}"$'\n'* ]]; then
    die "unsupported Go target: ${TARGET}"
fi

mkdir -p "${DIST_DIR}"
DIST_DIR="$(cd "${DIST_DIR}" && pwd)"
if [[ -z "${OUTPUT}" ]]; then
    if command -v zip >/dev/null 2>&1; then
        OUTPUT="${DIST_DIR}/${BUNDLE_NAME}-${target_os}-${target_arch}.zip"
    else
        OUTPUT="${DIST_DIR}/${BUNDLE_NAME}-${target_os}-${target_arch}.tar.gz"
    fi
fi
[[ "${OUTPUT}" == *.zip || "${OUTPUT}" == *.tar.gz ]] ||
    die "output path must end with .zip or .tar.gz"
mkdir -p "$(dirname "${OUTPUT}")"
OUTPUT="$(cd "$(dirname "${OUTPUT}")" && pwd)/$(basename "${OUTPUT}")"
rm -f "${OUTPUT}"

STAGE_DIR="$(mktemp -d "${TMPDIR:-/tmp}/go-agent-naming-monitoring.XXXXXX")"
bundle_dir="${STAGE_DIR}/${BUNDLE_NAME}"
mkdir -p "${bundle_dir}/bin" "${bundle_dir}/lib"

build_binary() {
    local output="$1"
    local package="$2"
    (
        cd "${REPO_ROOT}"
        CGO_ENABLED=0 GOOS="${target_os}" GOARCH="${target_arch}" \
            "${GO_BIN}" build -mod=readonly -trimpath -ldflags="-s -w" \
            -o "${output}" "${package}"
    )
}

printf '[package] building monitoring binaries for %s\n' "${TARGET}"
build_binary "${bundle_dir}/bin/agent-provider" \
    ./examples/a2a-agentcard/provider
build_binary "${bundle_dir}/bin/mcp-server" \
    ./examples/mcp/server
build_binary "${bundle_dir}/bin/monitoring-caller" \
    ./examples/monitoring
build_binary "${bundle_dir}/bin/scenario-endpoints" \
    ./integration/monitoring/cmd/scenario-endpoints
build_binary "${bundle_dir}/bin/scenario-caller" \
    ./integration/monitoring/cmd/scenario-caller
build_binary "${bundle_dir}/bin/push-relay" \
    ./integration/monitoring/cmd/push-relay

for script in lib.sh scenario.sh run-local-pull.sh run-cloud-push.sh cleanup.sh pack-logs.sh; do
    [[ -f "${SCRIPT_DIR}/${script}" ]] || die "missing script: ${script}"
    cp -p "${SCRIPT_DIR}/${script}" "${bundle_dir}/${script}"
done
for document in README.md README.zh_CN.md; do
    [[ -f "${SCRIPT_DIR}/${document}" ]] || die "missing document: ${document}"
    cp -p "${SCRIPT_DIR}/${document}" "${bundle_dir}/${document}"
done
cp -p "${REPO_ROOT}/internal/scripts/cleanup_common.sh" \
    "${bundle_dir}/lib/cleanup_common.sh"

find "${bundle_dir}" -type f -name '*.sh' -exec chmod +x {} +
find "${bundle_dir}/bin" -type f -exec chmod +x {} +

cat > "${bundle_dir}/USAGE.txt" <<'EOF'
go-agent-naming-polarismesh monitoring verification bundle

Local pull verification:
  POLARIS_SERVER=<host> \
  ./run-local-pull.sh

Mixed failure and latency pull verification:
  POLARIS_SERVER=<host> \
  ./run-local-pull.sh --scenario mixed

Cloud Pushgateway verification:
  POLARIS_SERVER=<host> \
  ./run-cloud-push.sh \
    --pushgateway-address http://<pushgateway>:9091

Mixed failure and latency Pushgateway verification:
  POLARIS_SERVER=<host> \
  ./run-cloud-push.sh --scenario mixed \
    --pushgateway-address http://<pushgateway>:9091

Keep Push processes after remote acceptance:
  POLARIS_SERVER=<host> \
  ./run-cloud-push.sh --keep-processes \
    --pushgateway-address http://<pushgateway>:9091

Polaris authentication is disabled by default, so the three Polaris tokens
are optional. Set POLARIS_TOKEN, POLARIS_SERVICE_TOKEN, and
POLARIS_CONSOLE_TOKEN only when the target environment enables authentication.

The run scripts remove the Polaris services confirmed to belong to the run.
Use --keep-remote to retain them. The push runner keeps the accepted gateway
batch records and acceptance markers in the run logs. Metric content is
validated by the local Go integration tests, not by the cloud runner.

--keep-processes retains the Push processes and their services. Stop them with
./cleanup.sh --run-id <id>-push before packaging the run logs.

Interrupted run cleanup:
  ./cleanup.sh --latest

Log transfer:
  ./pack-logs.sh
EOF

git_branch="unknown"
git_commit="unknown"
git_dirty="unknown"
if git -C "${REPO_ROOT}" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    git_branch="$(git -C "${REPO_ROOT}" rev-parse --abbrev-ref HEAD 2>/dev/null || true)"
    git_commit="$(git -C "${REPO_ROOT}" rev-parse --short=12 HEAD 2>/dev/null || true)"
    if [[ -n "$(git -C "${REPO_ROOT}" status --porcelain --untracked-files=normal 2>/dev/null)" ]]; then
        git_dirty="yes"
    else
        git_dirty="no"
    fi
fi

{
    printf 'format=1\n'
    printf 'built_at=%s\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')"
    printf 'git_branch=%s\n' "${git_branch}"
    printf 'git_commit=%s\n' "${git_commit}"
    printf 'git_dirty=%s\n' "${git_dirty}"
    printf 'execution=binary\n'
    printf 'target=%s\n' "${TARGET}"
    printf 'local_entrypoint=run-local-pull.sh\n'
    printf 'cloud_entrypoint=run-cloud-push.sh\n'
} > "${bundle_dir}/PACKAGE-INFO.txt"

required_files=(
    "USAGE.txt"
    "PACKAGE-INFO.txt"
    "README.md"
    "README.zh_CN.md"
    "lib.sh"
    "scenario.sh"
    "lib/cleanup_common.sh"
    "run-local-pull.sh"
    "run-cloud-push.sh"
    "cleanup.sh"
    "pack-logs.sh"
    "bin/agent-provider"
    "bin/mcp-server"
    "bin/monitoring-caller"
    "bin/scenario-endpoints"
    "bin/scenario-caller"
    "bin/push-relay"
)
for relative in "${required_files[@]}"; do
    [[ -f "${bundle_dir}/${relative}" ]] || die "package is missing ${relative}"
done

if [[ "${OUTPUT}" == *.zip ]]; then
    require_bin zip
    (
        cd "${STAGE_DIR}"
        COPYFILE_DISABLE=1 zip -rq -9 "${OUTPUT}" "${BUNDLE_NAME}"
    )
    if command -v unzip >/dev/null 2>&1; then
        unzip -tq "${OUTPUT}" >/dev/null || die "zip verification failed"
    fi
else
    tar -czf "${OUTPUT}" -C "${STAGE_DIR}" "${BUNDLE_NAME}"
fi

file_count="$(find "${bundle_dir}" -type f | wc -l | tr -d ' ')"
size="$(du -h "${OUTPUT}" | awk '{print $1}')"
checksum="$(sha256 "${OUTPUT}" || true)"

printf '[package] output: %s\n' "${OUTPUT}"
printf '[package] size: %s, files: %s\n' "${size}" "${file_count}"
if [[ -n "${checksum}" ]]; then
    printf '[package] sha256: %s\n' "${checksum}"
fi
printf '[package] cloud run: unzip, cd %s, then ./run-cloud-push.sh\n' "${BUNDLE_NAME}"
