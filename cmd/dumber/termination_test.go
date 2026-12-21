package main

import (
	"os"
	"syscall"
	"testing"
	"testing/synctest"
)

func TestHandleTermination(t *testing.T) {
	const hup, term, interrupt = syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT
	tests := []struct {
		name      string
		signals   []os.Signal
		wantForce os.Signal // nil when the signals must not force the exit
	}{
		{"single hangup", []os.Signal{hup}, nil},
		{"double hangup", []os.Signal{hup, hup}, nil},
		{"terminate then hangup", []os.Signal{term, hup}, nil},
		{"hangup then terminate", []os.Signal{hup, term}, term},
		{"hangup burst then terminate", []os.Signal{hup, hup, hup, hup, hup, term}, term},
		{"double terminate", []os.Signal{term, term}, term},
		{"terminate then interrupt", []os.Signal{term, interrupt}, interrupt},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				terminate, hangup := make(chan os.Signal, 2), make(chan os.Signal, 1)
				// Deliver like signal.Notify: drop the signal if the channel is full.
				deliver := func(sig os.Signal) {
					ch := terminate
					if sig == hup {
						ch = hangup
					}
					select {
					case ch <- sig:
					default:
					}
				}

				var quits, forces []os.Signal
				quitting := make(chan struct{})
				go handleTermination(terminate, hangup,
					func(sig os.Signal) {
						quits = append(quits, sig)
						<-quitting // later signals arrive while the quit is running
					},
					func(sig os.Signal) { forces = append(forces, sig) },
				)

				deliver(tt.signals[0])
				synctest.Wait()
				for _, sig := range tt.signals[1:] {
					deliver(sig)
				}
				close(quitting)
				synctest.Wait()

				if len(quits) != 1 || quits[0] != tt.signals[0] {
					t.Errorf("quit calls = %v, want one for %v", quits, tt.signals[0])
				}
				if tt.wantForce == nil {
					if len(forces) != 0 {
						t.Errorf("forced exit by %v, want none", forces)
					}
					deliver(term) // let the goroutine finish
					return
				}
				if len(forces) != 1 || forces[0] != tt.wantForce {
					t.Errorf("force calls = %v, want one for %v", forces, tt.wantForce)
				}
			})
		})
	}
}
