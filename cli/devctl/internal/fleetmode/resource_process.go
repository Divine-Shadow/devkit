package fleetmode

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"time"
)

type resourceProcessResult struct {
	data          []byte
	cleanupFailed bool
	diagnostic    *ResourceDiagnostic
}

// Legacy callers keep partial stdout and the existing fatal-cleanup flag.
func runResourceProcess(ctx context.Context, cmd *exec.Cmd, grace time.Duration) ([]byte, bool) {
	result := runResourceProcessDetailed(ctx, cmd, grace)
	return result.data, result.cleanupFailed
}

// Process exit and pipe EOF remain independent. The exit error cannot hide an
// unsettled pipe, and cleanup failure cannot erase the first observed failure.
func runResourceProcessDetailed(ctx context.Context, cmd *exec.Cmd, grace time.Duration) resourceProcessResult {
	result := resourceProcessResult{diagnostic: &ResourceDiagnostic{Stage: "helper", HelperOutcome: "verified_exit", CleanupOutcome: "settled"}}
	fail := func(stage, outcome string) {
		if result.diagnostic.HelperOutcome == "verified_exit" {
			result.diagnostic.Stage = stage
			result.diagnostic.HelperOutcome = outcome
		}
	}
	if ctx.Err() != nil {
		fail("helper_launch", "context_done")
		return result
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		fail("helper_pipe", "pipe_create_failed")
		return result
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		outR.Close()
		outW.Close()
		fail("helper_pipe", "pipe_create_failed")
		return result
	}
	defer outR.Close()
	defer errR.Close()
	cmd.Stdout = outW
	cmd.Stderr = errW
	if cmd.Start() != nil {
		outW.Close()
		errW.Close()
		fail("helper_launch", "launch_failed")
		return result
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
	process := make(chan error, 1)
	go func() { process <- cmd.Wait() }()
	settled := false
	acceptExit := func(err error) {
		if cmd.ProcessState == nil {
			result.cleanupFailed = true
			fail("helper_wait", "wait_failed")
			return
		}
		settled = true
		code := cmd.ProcessState.ExitCode()
		result.diagnostic.HelperExitCode = &code
		if err != nil {
			fail("helper_exit", "exit_failed")
		}
	}
	select {
	case err := <-process:
		acceptExit(err)
	case <-ctx.Done():
		outcome := "canceled"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			outcome = "timeout"
		}
		fail("helper_wait", outcome)
		cmd.Process.Kill()
		select {
		case err := <-process:
			acceptExit(err)
		case <-time.After(grace):
			result.cleanupFailed = true
		}
	}
	pipeFailure := false
	select {
	case clean := <-pipes:
		pipeFailure = !clean
	case <-time.After(grace):
		pipeFailure = true
		outR.Close()
		errR.Close()
		<-pipes
	}
	if pipeFailure {
		result.cleanupFailed = true
		fail("helper_pipe", "pipe_read_unsettled")
	}
	if !settled && pipeFailure {
		result.diagnostic.CleanupOutcome = "process_and_pipes_unsettled"
	} else if !settled {
		result.diagnostic.CleanupOutcome = "process_unsettled"
	} else if pipeFailure {
		result.diagnostic.CleanupOutcome = "pipes_unsettled"
	}
	if out.overflow {
		fail("helper_output", "output_overflow")
		return result
	}
	result.data = append([]byte(nil), out.Bytes()...)
	return result
}
