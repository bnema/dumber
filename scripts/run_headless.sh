#!/usr/bin/env bash
# Runs a command on a private, invisible NeferWL screen that is removed afterwards.
# The command cannot reach the display, D-Bus session or runtime directory in use.
# Needs neferwl, dbus-run-session and a Vulkan device (vulkan-swrast without a GPU).
# Usage: scripts/run_headless.sh make test
set -euo pipefail

if [ "$#" -eq 0 ]; then
	echo "usage: $0 command [args...]" >&2
	exit 2
fi
for tool in neferwl dbus-run-session; do
	if ! command -v "$tool" >/dev/null; then
		echo "$0: $tool is required" >&2
		exit 1
	fi
done

unset WAYLAND_DISPLAY WAYLAND_SOCKET DISPLAY XAUTHORITY DBUS_SESSION_BUS_ADDRESS
unset NEFERWL_SESSION NEFERWL_SOCKET NEFERWL_STATE NEFERWL_SLOT

dir=$(mktemp -d "${TMPDIR:-/tmp}/dumber-headless.XXXXXX")
id="dumber-$$"
export XDG_RUNTIME_DIR="$dir/runtime"
state="$dir/state"
mkdir -m 700 "$XDG_RUNTIME_DIR" "$state"
printf 'animations = off\n' >"$dir/config"

cleanup() {
	XDG_STATE_HOME="$state" neferwl session rm "$id" >/dev/null 2>&1 || true
	rm -rf --one-file-system -- "$dir" || true
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# The time limit removes the screen even if this script is killed.
if ! session=$(XDG_STATE_HOME="$state" neferwl session new --id "$id" --size 1280x800 --ttl 2h \
	--config "$dir/config" --env -- --no-terminal); then
	echo "$0: NeferWL did not start" >&2
	cat "$state/neferwl/sessions/$id/latest.log" >&2 || true
	exit 1
fi
WAYLAND_DISPLAY=$(sed -n 's/^WAYLAND_DISPLAY=//p' <<<"$session")
if [ ! -S "$XDG_RUNTIME_DIR/$WAYLAND_DISPLAY" ]; then
	echo "$0: NeferWL gave no usable display" >&2
	exit 1
fi
export WAYLAND_DISPLAY GDK_BACKEND=wayland

# Go runs each test on its own thread, but a GL context belongs to one thread:
# with GTK's GL renderer, tests that show windows crash at random.
export GSK_RENDERER=cairo

# Tests that need a display must run here, including those that open windows.
export DUMBER_REQUIRE_DISPLAY=1 DUMBER_GTK_WINDOW_TESTS=1

dbus-run-session -- "$@"
