package fleetdiag

import (
	"context"
	"io"
	"os"
	"os/exec"
)

const nativeTransportReadArgument = "__fleet-diagnostics-read-native-public-result"

// Only these two new public-input paths use this no-follow self-reader. The
// existing managed command supplies the same deadline/output/cleanup policy;
// the legacy publication reader is unchanged.
func readNativePublicBytes(ctx context.Context, path string) ([]byte, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return readRegularBytesCommand(ctx, exec.Command(executable, nativeTransportReadArgument, path))
}

func nativeTransportPublicReadFile(path string, stdout io.Writer) int {
	return nativeTransportPublicReadFileWithOpen(path, stdout, openNativeTransportPublicFile)
}

func nativeTransportPublicReadFileWithOpen(path string, stdout io.Writer, open func(string) (*os.File, error)) int {
	if !canonicalPublicObservationPath(path) {
		return 1
	}
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() {
		return 1
	}
	file, err := open(path)
	if err != nil {
		return 1
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(before, opened) || opened.Size() > nativeTransportEnvelopeLimit {
		return 1
	}
	data, err := io.ReadAll(io.LimitReader(file, nativeTransportEnvelopeLimit+1))
	if err != nil || len(data) > nativeTransportEnvelopeLimit {
		return 1
	}
	after, err := os.Lstat(path)
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(opened, after) {
		return 1
	}
	if _, err = stdout.Write(data); err != nil {
		return 1
	}
	return 0
}
