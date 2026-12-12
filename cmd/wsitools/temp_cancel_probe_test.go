//go:build integration

package main

// TEMP (wsitools#25): sweep the SIGINT delay to find a window where a cancel
// is missed. Remove before merging.

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
)

func TestTEMPCancelSweep(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix only")
	}
	in := filepath.Join(os.Getenv("WSI_TOOLS_TESTDIR"), "ndpi", "CMU-1.ndpi")
	if _, err := os.Stat(in); err != nil {
		t.Skip("fixture missing")
	}
	bin := findBinary(t)
	delays := []int{0, 5, 10, 20, 30, 50, 75, 100, 150, 200, 300, 500, 750, 1000, 1500, 2000, 3000}
	for rep := 0; rep < 3; rep++ {
		for _, ms := range delays {
			out := filepath.Join(t.TempDir(), "out.dzi")
			cmd := exec.Command(bin, "convert", "--to", "dzi", "-o", out, in)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			start := time.Now()
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			var sentAt time.Time
			sig := time.AfterFunc(time.Duration(ms)*time.Millisecond, func() {
				_ = cmd.Process.Signal(os.Interrupt)
			})
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			var err error
			select {
			case err = <-done:
			case <-time.After(time.Duration(ms)*time.Millisecond + 30*time.Second):
				_ = cmd.Process.Signal(syscall.SIGQUIT)
				time.Sleep(3 * time.Second)
				_ = cmd.Process.Kill()
				<-done
				t.Errorf("delay %dms: HUNG >30s; stderr:\n%s", ms, stderr.String())
				continue
			}
			sig.Stop()
			_ = sentAt
			total := time.Since(start)
			t.Logf("delay %4dms: exit after %v (%v) stderr=%q", ms, total, err, firstLine(stderr.String()))
		}
	}
}

func firstLine(s string) string {
	for i, c := range s {
		if c == '\n' {
			return s[:i]
		}
	}
	return s
}
