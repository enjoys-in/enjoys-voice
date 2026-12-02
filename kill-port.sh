#!/usr/bin/env bash
# ════════════════════════════════════════════════════════════════
#  kill-port.sh — stop whatever is listening on one or more ports
#
#  Usage:
#    ./kill-port.sh 3003            # one port
#    ./kill-port.sh 3003 3002 8085  # several ports
#
#  Works in Git Bash on Windows (netstat + taskkill) and on
#  Linux / macOS (lsof, falling back to fuser).
# ════════════════════════════════════════════════════════════════
set -euo pipefail

# ── Colors (disabled if not a TTY) ───────────────────────────────
if [[ -t 1 ]]; then
  BOLD=$'\033[1m'; RED=$'\033[31m'; GREEN=$'\033[32m'
  YELLOW=$'\033[33m'; RESET=$'\033[0m'
else
  BOLD=''; RED=''; GREEN=''; YELLOW=''; RESET=''
fi
warn() { printf '%s\n' "${YELLOW}$*${RESET}"; }
err()  { printf '%s\n' "${RED}$*${RESET}" >&2; }
ok()   { printf '%s\n' "${GREEN}$*${RESET}"; }

if [[ $# -eq 0 ]]; then
  err "Usage: $0 <port> [port ...]"
  exit 1
fi

case "$(uname -s)" in
  MINGW*|MSYS*|CYGWIN*) WINDOWS=1 ;;
  *)                    WINDOWS=0 ;;
esac

# PIDs listening on a TCP port, one per line.
pids_on_port() {
  local port="$1"
  if (( WINDOWS )); then
    netstat -ano -p tcp | awk -v p=":$port" '$4 == "LISTENING" && $2 ~ p"$" { print $5 }' | sort -u
  elif command -v lsof >/dev/null 2>&1; then
    lsof -t -iTCP:"$port" -sTCP:LISTEN 2>/dev/null | sort -u
  elif command -v fuser >/dev/null 2>&1; then
    fuser "$port"/tcp 2>/dev/null | tr ' ' '\n' | grep -E '^[0-9]+$' | sort -u
  else
    err "Need lsof or fuser to find processes on Linux/macOS."
    exit 1
  fi
}

kill_pid() {
  local pid="$1"
  if (( WINDOWS )); then
    taskkill //PID "$pid" //F >/dev/null
  else
    kill "$pid" 2>/dev/null || true
    sleep 0.5
    kill -0 "$pid" 2>/dev/null && kill -9 "$pid" 2>/dev/null || true
  fi
}

failed=0
for port in "$@"; do
  if ! [[ "$port" =~ ^[0-9]+$ ]] || (( port < 1 || port > 65535 )); then
    err "  skip '${port}' (not a port number)"
    failed=1
    continue
  fi
  mapfile -t pids < <(pids_on_port "$port")
  if [[ ${#pids[@]} -eq 0 ]]; then
    warn "  port ${port}: nothing listening"
    continue
  fi
  for pid in "${pids[@]}"; do
    [[ "$pid" == "0" ]] && continue
    if kill_pid "$pid"; then
      ok "  port ${BOLD}${port}${RESET}${GREEN}: killed pid ${pid}"
    else
      err "  port ${port}: could not kill pid ${pid}"
      failed=1
    fi
  done
done

exit "$failed"
