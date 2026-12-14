"""Wayland/GDK DMA-BUF smoke test: python scripts/test_cef_native_scale.py ./dumber"""

import os
import re
import subprocess
import sys
import tempfile
import time


def check(binary, ui_scale):
    env = dict(os.environ, DUMBER_DEFAULT_UI_SCALE=ui_scale,
               PUREGO_CEF2GTK_GDK_TRACE="1")
    with tempfile.TemporaryFile() as log:
        proc = subprocess.Popen([binary, "browse", "--ephemeral", "about:blank"],
                                env=env, stderr=log)
        try:
            deadline = time.monotonic() + 10
            while time.monotonic() < deadline and proc.poll() is None:
                trace = os.pread(log.fileno(), os.fstat(log.fileno()).st_size, 0)
                frames = re.findall(rb"dmabuf-present coded=(\d+)x(\d+) .*?expected_surface_pixels=(\d+)x(\d+)", trace)
                if len(frames) >= 2 and frames[-1] == frames[-2]:
                    w, h, expected_w, expected_h = map(int, frames[-1])
                    if min(expected_w, expected_h) > 1:
                        print(f"UI {ui_scale}: {w}x{h}, expected {expected_w}x{expected_h}")
                        if max(abs(w - expected_w), abs(h - expected_h)) > 1:
                            raise AssertionError("CEF backing size differs from GTK surface")
                        return
                time.sleep(0.1)
            raise RuntimeError("No GDK DMA-BUF presentation recorded")
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()


if __name__ == "__main__":
    for scale in ("1.1", "0.9"):
        check(sys.argv[1], scale)
