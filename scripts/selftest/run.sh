#!/bin/bash
# SPDX-License-Identifier: MPL-2.0
#
# Runs the self-test in a container, never on the desktop in use:
#
#   scripts/selftest/run.sh --linux-app bin/linux/1loop
#   scripts/selftest/run.sh --windows-app dist/1loop.exe --windows user@pc
#
# The arguments are selftest.py's. Without --windows the container has no
# network. SELFTEST_KEYBOARD=fr plays the Linux checks on a French keyboard.
set -euo pipefail
here=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
docker build -q -t 1loop-selftest "$here" >/dev/null

mounts=() args=() network=none out=selftest-out
while [ $# -gt 0 ]; do
	case $1 in
	--linux-app | --windows-app)
		mounts+=(-v "$(realpath -- "$2"):/apps/${1#--}:ro") args+=("$1" "/apps/${1#--}") && shift 2 ;;
	--out) out=$2 && shift 2 ;;
	--windows) network=bridge args+=("$1" "$2") && shift 2 ;;
	*) args+=("$1") && shift ;;
	esac
done
mkdir -p "$out"
[ -e "$out/.gitignore" ] || echo '*' >"$out/.gitignore" # captures are never committed
out=$out/$(date +%Y%m%d-%H%M%S)
mkdir -p "$out"
known=${SELFTEST_KNOWN_HOSTS:-$HOME/.ssh/known_hosts}
if [ "$network" = bridge ]; then
	mounts+=(-v "$(realpath -- "$known"):/known_hosts:ro")
	export SELFTEST_SSH_OPTIONS="-o UserKnownHostsFile=/known_hosts ${SELFTEST_SSH_OPTIONS:-}"
	if [ -n "${SSH_AUTH_SOCK:-}" ]; then mounts+=(-v "$SSH_AUTH_SOCK:/ssh-agent" -e SSH_AUTH_SOCK=/ssh-agent); fi
fi
exec docker run --rm --init --network "$network" --shm-size 512m -u "$(id -u):$(id -g)" \
	-v /etc/passwd:/etc/passwd:ro -v "$here:/selftest:ro" -v "$(realpath -- "$out"):/out" "${mounts[@]}" \
	-e HOME=/tmp/home -e PYTHONDONTWRITEBYTECODE=1 -e SSHPASS -e SELFTEST_SSH_OPTIONS -e SELFTEST_KEYBOARD \
	1loop-selftest sh -c 'mkdir -p /tmp/home; exec python3 /selftest/selftest.py "$@"' sh --out /out "${args[@]}"
