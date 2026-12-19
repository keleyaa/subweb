package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestR53SignalChild(t *testing.T) {
	name := os.Getenv("SUBWEB_R53_TEST_COMMAND")
	if name == "" {
		return
	}
	ctx, stop := commandContext(name)
	defer stop()
	fmt.Println("ready")
	<-ctx.Done()
	fmt.Println("canceled")
	for {
		time.Sleep(time.Second)
	}
}

func TestR53CommandSignals(t *testing.T) {
	for _, tc := range []struct {
		command  string
		signal   syscall.Signal
		maintain bool
	}{
		{"logs", syscall.SIGINT, false},
		{"__write-db", syscall.SIGTERM, false},
		{"backup", syscall.SIGINT, true},
		{"migrate-redis", syscall.SIGTERM, true},
	} {
		t.Run(tc.command, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestR53SignalChild$")
			cmd.Env = append(os.Environ(), "SUBWEB_R53_TEST_COMMAND="+tc.command)
			output, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}()
			lines := make(chan string, 2)
			go func() {
				scanner := bufio.NewScanner(output)
				for scanner.Scan() {
					lines <- scanner.Text()
				}
				close(lines)
			}()
			expect := func(want string) {
				t.Helper()
				select {
				case line := <-lines:
					if line != want {
						t.Fatalf("child said %q, want %q", line, want)
					}
				case <-time.After(3 * time.Second):
					t.Fatalf("child did not report %q", want)
				}
			}
			expect("ready")
			if err := cmd.Process.Signal(tc.signal); err != nil {
				t.Fatal(err)
			}
			expect("canceled")
			if tc.maintain {
				// An immediate extra signal must give cleanup a chance.
				if err := cmd.Process.Signal(tc.signal); err != nil {
					t.Fatal(err)
				}
				time.Sleep(maintenanceSignalGrace + 50*time.Millisecond)
			} else {
				// NotifyContext's AfterFunc restores the disposition.
				time.Sleep(50 * time.Millisecond)
			}
			if err := cmd.Process.Signal(tc.signal); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				var exit *exec.ExitError
				if !errors.As(err, &exit) {
					t.Fatalf("expected forced exit, got %v", err)
				}
				status := exit.Sys().(syscall.WaitStatus)
				if tc.maintain {
					if status.ExitStatus() != 128+int(tc.signal) {
						t.Fatalf("maintenance exit status=%v", status)
					}
				} else if !status.Signaled() || status.Signal() != tc.signal {
					t.Fatalf("default signal result=%v", status)
				}
			case <-time.After(3 * time.Second):
				_ = cmd.Process.Kill()
				<-done
				t.Fatal("second signal was swallowed")
			}
		})
	}
}
