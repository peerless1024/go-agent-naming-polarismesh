#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
source "${script_dir}/lib.sh"

scratch="$(mktemp -d "${TMPDIR:-/tmp}/monitoring-keep-processes.XXXXXX")"
retained_pid=""
cleanup() {
    if [[ -n "${retained_pid}" ]] && kill -0 "${retained_pid}" 2>/dev/null; then
        kill "${retained_pid}" 2>/dev/null || true
        wait "${retained_pid}" 2>/dev/null || true
    fi
    rm -rf "${scratch}"
}
trap cleanup EXIT

RUN_DIR="${scratch}/run"
PROCESS_FILE="${RUN_DIR}/processes.tsv"
RUN_ID=keep
MONITORING_MODE=push
NAMESPACE=regression
KEEP_PROCESSES=true
KEEP_REMOTE=true
CLEANUP_DONE=false
mkdir -p "${RUN_DIR}"

start_process retained "${RUN_DIR}/retained.log" sleep 30
retained_pid="${PROCESS_PIDS[0]}"

(
    on_exit
) > "${scratch}/on-exit.log" 2>&1

kill -0 "${retained_pid}"
[[ ! -e "${RUN_DIR}.zip" && ! -e "${RUN_DIR}.tar.gz" ]]
grep -Fq "process retained: role=retained pid=${retained_pid}" "${scratch}/on-exit.log"
grep -Fq "./cleanup.sh --run-id keep-push" "${scratch}/on-exit.log"

kill "${retained_pid}"
wait "${retained_pid}" 2>/dev/null || true
retained_pid=""

if bash "${script_dir}/run-local-pull.sh" --keep-processes \
    > "${scratch}/pull.log" 2>&1; then
    echo "run-local-pull.sh accepted --keep-processes" >&2
    exit 1
fi
grep -Fq -- "--keep-processes is only supported by run-cloud-push.sh" "${scratch}/pull.log"

echo "[OK] retained Push processes and Pull rejection verified"
