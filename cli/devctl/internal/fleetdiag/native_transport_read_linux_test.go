package fleetdiag

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestNativeTransportPublicReadNoFollowOpenedIdentity(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "public.json")
	body := []byte(`{"public":"metadata"}`)
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if code := nativeTransportPublicReadFile(path, &output); code != 0 || !bytes.Equal(output.Bytes(), body) {
		t.Fatalf("regular public input refused: code=%d output=%q", code, output.Bytes())
	}
	alias := filepath.Join(dir, "symlink.json")
	if err := os.Symlink(path, alias); err != nil {
		t.Fatal(err)
	}
	output.Reset()
	if code := nativeTransportPublicReadFile(alias, &output); code == 0 || output.Len() != 0 {
		t.Fatal("final symlink followed")
	}
	// Deterministic substitution after opening the real file: both symlinks to
	// that same inode and replacements by a new regular inode must refuse before
	// returning bytes. The production opener itself retains atomic O_NOFOLLOW.
	for _, kind := range []string{"symlink-same-file", "regular-replacement"} {
		t.Run(kind, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "public.json")
			if err := os.WriteFile(p, body, 0600); err != nil {
				t.Fatal(err)
			}
			swap := func(name string) (*os.File, error) {
				f, err := openNativeTransportPublicFile(name)
				if err != nil {
					return nil, err
				}
				saved := name + ".original"
				if err = os.Rename(name, saved); err != nil {
					f.Close()
					return nil, err
				}
				if kind == "symlink-same-file" {
					err = os.Symlink(saved, name)
				} else {
					err = os.WriteFile(name, body, 0600)
				}
				if err != nil {
					f.Close()
					return nil, err
				}
				return f, nil
			}
			var out bytes.Buffer
			if code := nativeTransportPublicReadFileWithOpen(p, &out, swap); code == 0 || out.Len() != 0 {
				t.Fatal("substituted public path returned bytes")
			}
		})
	}
}

func TestNativeTransportResultsManagedReaderRejectsSymlinksAndSpecialInputs(t *testing.T) {
	for _, field := range []string{"notification", "result"} {
		t.Run(field, func(t *testing.T) {
			pin, row, _ := transportResultFixture(t)
			path := pin.NativeActivityResultPath
			if field == "notification" {
				path = pin.NativeActivityNotificationPath
			}
			saved := path + ".original"
			if err := os.Rename(path, saved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(saved, path); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if _, err := readCurrentWorker(ctx, pin); err == nil {
				t.Fatal("configured worker followed public symlink")
			}
			if _, err := readNativeActivity(ctx, pin, row); err == nil {
				t.Fatal("configured native reader followed public symlink")
			}
		})
	}
	for _, kind := range []string{"directory", "fifo", "oversized"} {
		t.Run(kind, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "input")
			switch kind {
			case "directory":
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			case "fifo":
				if err := syscall.Mkfifo(path, 0600); err != nil {
					t.Fatal(err)
				}
			case "oversized":
				if err := os.WriteFile(path, []byte(strings.Repeat("x", nativeTransportEnvelopeLimit+1)), 0600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if _, err := readNativePublicBytes(ctx, path); err == nil {
				t.Fatal("special/oversized public input accepted")
			}
		})
	}
}
