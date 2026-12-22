#!/usr/bin/env bash
# Runs a command on a private, invisible NeferWL screen that is removed afterwards.
# The command gets its own display, D-Bus session and runtime directory instead of
# the ones in use. This is not a sandbox: files and network stay reachable.
# Needs neferwl, dbus-run-session and a Vulkan device (vulkan-swrast without a GPU).
# Usage: scripts/run_headless.sh go test ./internal/ui/...
set -euo pipefail

if [ "$#" -eq 0 ]; then
	echo "usage: $0 command [args...]" >&2
	exit 2
fi
for tool in neferwl dbus-run-session setsid; do
	if ! command -v "$tool" >/dev/null; then
		echo "$0: $tool is required" >&2
		exit 1
	fi
done

unset WAYLAND_DISPLAY WAYLAND_SOCKET DISPLAY XAUTHORITY DBUS_SESSION_BUS_ADDRESS
unset "${!NEFERWL_@}" # some of them point at the live session

# Not under TMPDIR: socket paths are limited to 107 bytes.
dir=$(mktemp -d /tmp/dumber-headless.XXXXXX)
id=headless
started=
pid=

# stop_command ends the command and everything left in its process group.
stop_command() {
	[ -n "$pid" ] || return 0
	kill -TERM -- "-$pid" 2>/dev/null || return 0
	for _ in {1..50}; do
		kill -0 -- "-$pid" 2>/dev/null || return 0
		sleep 0.1
	done
	kill -KILL -- "-$pid" 2>/dev/null || true
}

cleanup() {
	status=$?
	trap - EXIT
	trap '' INT TERM
	stop_command
	if [ -n "$started" ] && ! XDG_STATE_HOME="$dir/state" neferwl session rm "$id" >/dev/null; then
		echo "$0: the screen may still run; stop it with:" >&2
		echo "  XDG_RUNTIME_DIR=$dir/runtime neferwl session rm $id" >&2
		exit "$((status ? status : 1))"
	fi
	rm -rf --one-file-system -- "$dir" || echo "$0: could not remove $dir" >&2
	exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

export XDG_RUNTIME_DIR="$dir/runtime"
mkdir -m 700 "$XDG_RUNTIME_DIR" "$dir/state"
printf 'animations = off\n' >"$dir/config"

# The time limit removes the screen even if this script is killed.
if ! session=$(XDG_STATE_HOME="$dir/state" neferwl session new --id "$id" --size 1280x800 --ttl 2h \
	--config "$dir/config" --env -- --no-terminal); then
	echo "$0: NeferWL did not start" >&2
	cat "$dir/state/neferwl/sessions/$id/latest.log" >&2 || true
	exit 1
fi
started=1
WAYLAND_DISPLAY=$(sed -n 's/^WAYLAND_DISPLAY=//p' <<<"$session")
if [ ! -S "$XDG_RUNTIME_DIR/$WAYLAND_DISPLAY" ]; then
	echo "$0: NeferWL gave no usable display" >&2
	exit 1
fi
export WAYLAND_DISPLAY GDK_BACKEND=wayland NEFERWL_SESSION="$id"

# Go tests can run on different OS threads, but a GL context belongs to one:
# with GTK's GL renderer, tests that show windows crash at random.
export GSK_RENDERER=cairo

# Tests that need a display must run here, including those that open windows.
export DUMBER_REQUIRE_DISPLAY=1 DUMBER_GTK_WINDOW_TESTS=1

# In its own process group and waited for in the background, so that a signal to
# this script stops the command at once.
setsid dbus-run-session -- "$@" &
pid=$!
wait "$pid"
