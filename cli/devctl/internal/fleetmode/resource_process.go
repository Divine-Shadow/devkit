package fleetmode

import (
	"context"
	"io"
	"os"
	"os/exec"
	"time"
)

// runResourceProcess supervises process settlement and pipe EOF independently.
// Cmd.Wait's error precedence cannot prove whether inherited pipes settled.
// Callers construct only the fixed resource commands; input cannot select argv.
func runResourceProcess(ctx context.Context, cmd *exec.Cmd, grace time.Duration) ([]byte, bool) {
	if ctx.Err() != nil {
		return nil, false
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		return nil, false
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		outR.Close()
		outW.Close()
		return nil, false
	}
	defer outR.Close()
	defer errR.Close()
	cmd.Stdout = outW
	cmd.Stderr = errW
	if cmd.Start() != nil {
		outW.Close()
		errW.Close()
		return nil, false
	}
	outW.Close()
	errW.Close()
	out := &cappedOutput{limit: 64 << 10}
	discard := &cappedOutput{limit: 4 << 10}
	pipes := make(chan bool, 1)
	go func() {
		done := make(chan error, 1)
		go func() { _, err := io.Copy(discard, errR); done <- err }()
		_, err := io.Copy(out, outR)
		other := <-done
		pipes <- err == nil && other == nil
	}()
	process := make(chan struct{})
	go func() { cmd.Wait(); close(process) }()
	failed := false
	select {
	case <-process:
	case <-ctx.Done():
		cmd.Process.Kill()
		select {
		case <-process:
		case <-time.After(grace):
			failed = true
		}
	}
	select {
	case clean := <-pipes:
		failed = failed || !clean
	case <-time.After(grace):
		failed = true
		outR.Close()
		errR.Close()
		<-pipes
	}
	if out.overflow {
		return nil, failed
	}
	return append([]byte(nil), out.Bytes()...), failed
}
