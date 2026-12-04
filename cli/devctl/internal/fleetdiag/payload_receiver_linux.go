package fleetdiag

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func inspectImmutableReceiver(path string) (receiverQualification, error) {
	var result receiverQualification
	if !immutableReceiverPath(path) {
		return result, fmt.Errorf("mutable receiver path")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || !immutableReceiverPath(resolved) {
		return result, fmt.Errorf("receiver is not an immutable store object")
	}
	parts := strings.Split(strings.TrimPrefix(resolved, "/nix/store/"), "/")
	directory := "/nix/store"
	for _, part := range parts[:len(parts)-1] {
		directory = filepath.Join(directory, part)
		info, err := os.Lstat(directory)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0222 != 0 {
			return result, fmt.Errorf("mutable receiver directory")
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || stat.Uid != 0 {
			return result, fmt.Errorf("unqualified receiver directory owner")
		}
	}
	fd, err := syscall.Open(resolved, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return result, err
	}
	file := os.NewFile(uintptr(fd), resolved)
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0222 != 0 || info.Mode().Perm()&0111 == 0 || info.Size() < 1 || info.Size() > payloadReceiverMaximumBytes {
		return result, fmt.Errorf("unqualified receiver file")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != 0 {
		return result, fmt.Errorf("unqualified receiver owner")
	}
	digest := sha256.New()
	count, err := io.Copy(digest, io.LimitReader(file, payloadReceiverMaximumBytes+1))
	if err != nil || count != info.Size() || count > payloadReceiverMaximumBytes {
		return result, fmt.Errorf("receiver digest unavailable")
	}
	after, err := file.Stat()
	if err != nil || !os.SameFile(info, after) || info.Size() != after.Size() || info.ModTime() != after.ModTime() || info.Mode() != after.Mode() {
		return result, fmt.Errorf("receiver changed during qualification")
	}
	device, inode, uid, mode, size := uint64(stat.Dev), uint64(stat.Ino), stat.Uid, stat.Mode, info.Size()
	return receiverQualification{Path: resolved, SHA256: fmt.Sprintf("%x", digest.Sum(nil)), Device: &device, Inode: &inode, UID: &uid, Mode: &mode, Size: &size}, nil
}
