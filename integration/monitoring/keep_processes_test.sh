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
mkdir -p "${RUN_DIR}" "${scratch}/bin"

printf '%s\n' \
    '#!/usr/bin/env bash' \
    'sleep 0.3' \
    'exec "$@"' > "${scratch}/bin/nohup"
chmod +x "${scratch}/bin/nohup"
export PATH="${scratch}/bin:${PATH}"

! process_command_matches sleep "bash ${scratch}/bin/nohup sleep 30"
! process_command_matches sleep "nohup /bin/sleep 30"
process_command_matches sleep "/bin/sleep 30"
process_command_matches stub-caller "/usr/bin/env bash ${scratch}/stub-caller -trigger-addr 127.0.0.1:18080"

start_process retained "${RUN_DIR}/retained.log" sleep 30
retained_pid="${PROCESS_PIDS[0]}"
process_command_matches sleep "${PROCESS_COMMANDS[0]}"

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

parse_common_args --keep-processes
[[ "${KEEP_PROCESSES}" == "true" && "${TRIGGER_ADDR}" == "127.0.0.1:18080" ]]
KEEP_PROCESSES=false
TRIGGER_ADDR=""
parse_common_args --keep-processes --trigger-addr 127.0.0.1:19000
[[ "${TRIGGER_ADDR}" == "127.0.0.1:19000" ]]

if (POLARIS_SERVER=unused.test; TRIGGER_ADDR=0.0.0.0:18080; validate_common) \
    > "${scratch}/trigger.log" 2>&1; then
    echo "validate_common accepted a non-loopback trigger address" >&2
    exit 1
fi
grep -Fq -- "--trigger-addr must bind a loopback host" "${scratch}/trigger.log"

bash "${script_dir}/run-local-pull.sh" --help > "${scratch}/pull-help.log" 2>&1
grep -Fq -- "--keep-processes" "${scratch}/pull-help.log"
grep -Fq -- "--trigger-addr" "${scratch}/pull-help.log"

stub_caller="${scratch}/stub-caller"
printf '%s\n' \
    '#!/usr/bin/env bash' \
    "printf '%s\\n' \"\$@\" > '${scratch}/caller-args.txt'" \
    'echo "Calls completed; SDK remains running for collection. Press Ctrl+C to stop."' \
    'echo "Trigger ready: curl -X POST http://127.0.0.1:18080/trigger replays one round of calls"' \
    'sleep 30' > "${stub_caller}"
chmod +x "${stub_caller}"

RUN_DIR="${scratch}/caller-run"
mkdir -p "${RUN_DIR}"
PROCESS_FILE="${RUN_DIR}/processes.tsv"
PROCESS_PIDS=()
PROCESS_ROLES=()
PROCESS_LOGS=()
PROCESS_STARTS=()
PROCESS_COMMANDS=()
KEEP_PROCESSES=true
TRIGGER_ADDR=127.0.0.1:18080
CALLER_BIN="${stub_caller}"
start_caller
caller_pid="${PROCESS_PIDS[${#PROCESS_PIDS[@]} - 1]}"
process_command_matches stub-caller "${PROCESS_COMMANDS[${#PROCESS_COMMANDS[@]} - 1]}"
grep -Fq -- "-trigger-addr" "${scratch}/caller-args.txt"
grep -Fxq -- "127.0.0.1:18080" "${scratch}/caller-args.txt"
kill "${caller_pid}" 2>/dev/null || true
wait "${caller_pid}" 2>/dev/null || true

echo "[OK] retained processes and trigger endpoint wiring verified"
