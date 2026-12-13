#!/usr/bin/env bash
# Read-only host/engine checks; never prune, delete data or change global settings.
aide_check_disk() {
  local phase="${1:-start}" project_dir="${2:-${PROJECT_DIR:-.}}" minimum=10485760 path available
  [[ "$phase" != build ]] || minimum=20971520
  for path in / "$project_dir"; do
    available="$(LC_ALL=C df -Pk "$path" | awk 'END {print $4}')" || return 1
    if [[ ! "$available" =~ ^[0-9]+$ ]]; then
      echo "AIDE: cannot determine free disk space for $path; startup stopped." >&2; return 1
    fi
    if (( available < minimum )); then
      echo "AIDE: insufficient disk space at $path (${available} KiB free; need $((minimum / 1048576)) GiB for $phase). Free rebuildable cache, then retry; user data was not deleted." >&2
      return 1
    fi
  done
}
aide_check_engine_resources() {
  local memory cpus
  memory="$("$DOCKER_BIN" info --format '{{.MemTotal}}')" || return 1
  cpus="$("$DOCKER_BIN" info --format '{{.NCPU}}')" || return 1
  [[ "$memory" =~ ^[0-9]+$ && "$cpus" =~ ^[0-9]+$ ]] || { echo 'AIDE: invalid Docker resource report.' >&2; return 1; }
  if (( memory < 4294967296 )); then
    echo 'AIDE: Docker requires at least 4 GiB; 6 GiB is recommended with native CAD. Adjust Docker Desktop resources and retry.' >&2; return 1
  fi
  echo "Docker budget: $((memory / 1048576)) MiB / $cpus CPUs; AIDE container memory is capped at 80% of the lower host/engine total; container swap uses Docker VM capacity; rotating logs 3 x 10 MiB per service."
  if (( memory > 8589934592 || cpus > 4 )); then
    echo 'AIDE: Docker global allocation is high. On a 16 GiB Mac use about 6 GiB / 4 CPUs; check Docker Desktop disk limit too. Global settings were not changed.' >&2
  fi
}

aide_configure_memory_limit() {
  local docker_bin="${1:-${DOCKER_BIN:-docker}}" project_dir="${2:-${PROJECT_DIR:-.}}" memory_mib
  if [[ ! -r "$project_dir/scripts/memory-controller.py" ]] || ! command -v python3 >/dev/null 2>&1; then
    echo 'AIDE: cannot calculate the host memory ceiling; startup stopped to avoid an unbounded container budget.' >&2
    return 1
  fi
  memory_mib="$(python3 "$project_dir/scripts/memory-controller.py" initial --root "$project_dir" --docker "$docker_bin")" || {
    echo 'AIDE: cannot calculate the 80% host/engine memory ceiling; startup stopped.' >&2
    return 1
  }
  if [[ ! "$memory_mib" =~ ^[0-9]+$ ]] || (( memory_mib < 1024 )); then
    echo "AIDE: invalid initial memory budget: ${memory_mib:-empty} MiB." >&2
    return 1
  fi
  export AIDE_MEMORY_LIMIT="${memory_mib}m"
  echo "AIDE container memory limit: ${AIDE_MEMORY_LIMIT} (at most 80% of the lower host/Docker memory total)."
}
