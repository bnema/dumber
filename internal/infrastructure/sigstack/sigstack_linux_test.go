//go:build linux && (amd64 || arm64)

package sigstack

import (
	"os"
	"os/signal"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestRepairSignalOnStackRestoresFlag(t *testing.T) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, unix.SIGUSR2)
	defer signal.Stop(ch)

	var orig kernelSigaction
	if err := rtSigaction(int(unix.SIGUSR2), nil, &orig); err != nil {
		t.Fatalf("read: %v", err)
	}
	if orig.flags&saOnStackFlag == 0 {
		t.Fatalf("expected Go handler to use SA_ONSTACK, flags=%#x", orig.flags)
	}
	t.Cleanup(func() {
		o := orig
		if err := rtSigaction(int(unix.SIGUSR2), &o, nil); err != nil {
			t.Errorf("restore: %v", err)
		}
	})

	broken := orig
	broken.flags &^= saOnStackFlag
	if err := rtSigaction(int(unix.SIGUSR2), &broken, nil); err != nil {
		t.Fatalf("clear onstack: %v", err)
	}

	res := Repair()
	found := false
	for _, r := range res.Repaired {
		if r.Signal == int(unix.SIGUSR2) {
			found = true
			if r.Name != "SIGUSR2" || r.Handler != orig.handler {
				t.Fatalf("unexpected repair entry %+v", r)
			}
		}
	}
	if !found {
		t.Fatalf("SIGUSR2 not repaired: %+v", res)
	}

	var after kernelSigaction
	if err := rtSigaction(int(unix.SIGUSR2), nil, &after); err != nil {
		t.Fatalf("read after: %v", err)
	}
	if after != orig {
		t.Fatalf("after repair %+v, want %+v", after, orig)
	}
}

func TestRepairSkipsListedSignals(t *testing.T) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, unix.SIGUSR2)
	defer signal.Stop(ch)

	var orig kernelSigaction
	if err := rtSigaction(int(unix.SIGUSR2), nil, &orig); err != nil {
		t.Fatalf("read: %v", err)
	}
	t.Cleanup(func() {
		o := orig
		if err := rtSigaction(int(unix.SIGUSR2), &o, nil); err != nil {
			t.Errorf("restore: %v", err)
		}
	})

	broken := orig
	broken.flags &^= saOnStackFlag
	if err := rtSigaction(int(unix.SIGUSR2), &broken, nil); err != nil {
		t.Fatalf("clear onstack: %v", err)
	}

	res := Repair(int(unix.SIGUSR2))
	for _, r := range res.Repaired {
		if r.Signal == int(unix.SIGUSR2) {
			t.Fatalf("skipped signal was repaired: %+v", r)
		}
	}
	var after kernelSigaction
	if err := rtSigaction(int(unix.SIGUSR2), nil, &after); err != nil {
		t.Fatalf("read after: %v", err)
	}
	if after.flags&saOnStackFlag != 0 {
		t.Fatalf("skipped signal gained SA_ONSTACK: flags=%#x", after.flags)
	}
}

// takeOver installs a handler like the one Chromium sets for termination
// signals: a different function, without SA_ONSTACK and with another mask.
func takeOver(t *testing.T, sig int, orig kernelSigaction) {
	t.Helper()
	foreign := orig
	foreign.handler = orig.handler + 1
	foreign.flags &^= saOnStackFlag
	foreign.mask = 0
	if err := rtSigaction(sig, &foreign, nil); err != nil {
		t.Fatalf("take over signal %d: %v", sig, err)
	}
}

func TestSnapshotRestoresReplacedHandler(t *testing.T) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, unix.SIGUSR2)
	defer signal.Stop(ch)

	var orig kernelSigaction
	if err := rtSigaction(int(unix.SIGUSR2), nil, &orig); err != nil {
		t.Fatalf("read: %v", err)
	}
	t.Cleanup(func() {
		o := orig
		if err := rtSigaction(int(unix.SIGUSR2), &o, nil); err != nil {
			t.Errorf("restore: %v", err)
		}
	})

	snap := Capture(int(unix.SIGUSR2))
	takeOver(t, int(unix.SIGUSR2), orig)
	if err := snap.Restore(); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	var after kernelSigaction
	if err := rtSigaction(int(unix.SIGUSR2), nil, &after); err != nil {
		t.Fatalf("read after: %v", err)
	}
	if after != orig {
		t.Fatalf("after restore %+v, want %+v", after, orig)
	}

	// The channel receives the signal again, which Repair alone cannot do.
	if err := unix.Kill(os.Getpid(), unix.SIGUSR2); err != nil {
		t.Fatalf("kill: %v", err)
	}
	select {
	case got := <-ch:
		if got != unix.SIGUSR2 {
			t.Fatalf("received %v, want SIGUSR2", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("SIGUSR2 not received after restore")
	}
}

func TestSnapshotRestoresIgnoredSignalAndLeavesOthers(t *testing.T) {
	var usr1, usr2 kernelSigaction
	for sig, act := range map[int]*kernelSigaction{int(unix.SIGUSR1): &usr1, int(unix.SIGUSR2): &usr2} {
		if err := rtSigaction(sig, nil, act); err != nil {
			t.Fatalf("read signal %d: %v", sig, err)
		}
		t.Cleanup(func() {
			if err := rtSigaction(sig, act, nil); err != nil {
				t.Errorf("restore signal %d: %v", sig, err)
			}
		})
	}
	ignored := usr2
	ignored.handler = sigHandlerIgnore
	if err := rtSigaction(int(unix.SIGUSR2), &ignored, nil); err != nil {
		t.Fatalf("ignore: %v", err)
	}

	snap := Capture(int(unix.SIGUSR2))
	takeOver(t, int(unix.SIGUSR2), usr2)
	takeOver(t, int(unix.SIGUSR1), usr1)
	if err := snap.Restore(); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	var after kernelSigaction
	if err := rtSigaction(int(unix.SIGUSR2), nil, &after); err != nil {
		t.Fatalf("read SIGUSR2: %v", err)
	}
	if after != ignored {
		t.Fatalf("SIGUSR2 after restore %+v, want ignored %+v", after, ignored)
	}
	if err := rtSigaction(int(unix.SIGUSR1), nil, &after); err != nil {
		t.Fatalf("read SIGUSR1: %v", err)
	}
	if after.handler == usr1.handler {
		t.Fatal("SIGUSR1 was not captured but got restored")
	}
}

func TestSnapshotReportsCaptureFailure(t *testing.T) {
	if err := Capture(65).Restore(); err == nil {
		t.Fatal("expected an error for an invalid signal number")
	}
}
