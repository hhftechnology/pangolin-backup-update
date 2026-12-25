package controller

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
)

// gnuStackStream is a stack stream padded to GNU tar's default 10 KiB record.
func gnuStackStream(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := writeStackFiles(&b); err != nil {
		t.Fatal(err)
	}
	if rem := b.Len() % 10240; rem != 0 {
		b.Write(make([]byte, 10240-rem))
	}
	return b.Bytes()
}

// The live retest saw every managed backup fail here: the controller stopped
// reading at the end marker and closed the pipe while SSH still sent padding.
func TestCaptureStackFilesReadsGNURecordPadding(t *testing.T) {
	stream := gnuStackStream(t)
	var written int64
	src := &remoteSource{transport: func(_ context.Context, _ *remoteSource, _ string, out io.Writer) error {
		// SSH delivers in small pieces, so padding arrives after the marker.
		for i := 0; i < len(stream); i += 1024 {
			n, err := out.Write(stream[i:min(i+1024, len(stream))])
			written += int64(n)
			if err != nil {
				return err
			}
		}
		return nil
	}}
	if err := src.captureStackFiles(context.Background(), t.TempDir(), 1<<20); err != nil {
		t.Fatalf("valid GNU stream refused after %d of %d bytes: %v", written, len(stream), err)
	}
	if written != int64(len(stream)) {
		t.Fatalf("stream read only %d of %d bytes", written, len(stream))
	}
}

func TestCaptureStackFilesKeepsLateRemoteErrors(t *testing.T) {
	stream := gnuStackStream(t)
	late := errors.New("Process exited with status 2")
	src := &remoteSource{transport: func(_ context.Context, _ *remoteSource, _ string, out io.Writer) error {
		if _, err := out.Write(stream); err != nil {
			return err
		}
		return late
	}}
	err := src.captureStackFiles(context.Background(), t.TempDir(), 1<<20)
	if !errors.Is(err, backup.ErrStackFiles) || !errors.Is(err, late) {
		t.Fatalf("late SSH failure was hidden: %v", err)
	}
	bad := append(append([]byte{}, stream...), 'x')
	src.transport = func(_ context.Context, _ *remoteSource, _ string, out io.Writer) error {
		_, err := out.Write(bad)
		return err
	}
	if err := src.captureStackFiles(context.Background(), t.TempDir(), 1<<20); !errors.Is(err, backup.ErrStackFiles) {
		t.Fatalf("data after padding accepted: %v", err)
	}
}
