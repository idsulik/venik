package transcript

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type Result struct {
	Path    string `json:"path"`
	Before  int64  `json:"before_bytes"`
	After   int64  `json:"after_bytes"`
	Images  int    `json:"image_blocks"`
	Backup  string `json:"backup,omitempty"`
	Skipped string `json:"skipped,omitempty"`
}

type counter int64

func (c *counter) Write(p []byte) (int, error) { *c += counter(len(p)); return len(p), nil }

// Recompress even for previews to measure the actual replacement size.
func convert(ctx context.Context, in io.Reader, out io.Writer, agent string, zst bool) (int, error) {
	if !zst {
		return transform(in, out, agent)
	}
	dec := exec.CommandContext(ctx, "zstd", "-qdc")
	dec.Stdin = in
	src, err := dec.StdoutPipe()
	if err != nil {
		return 0, err
	}
	defer src.Close()
	enc := exec.CommandContext(ctx, "zstd", "-qc")
	enc.Stdout = out
	dst, err := enc.StdinPipe()
	if err != nil {
		return 0, err
	}
	defer dst.Close()
	if err = dec.Start(); err != nil {
		return 0, fmt.Errorf("zstd decompression: %w", err)
	}
	if err = enc.Start(); err != nil {
		src.Close()
		dec.Wait()
		return 0, err
	}
	n, err := transform(src, dst, agent)
	src.Close()
	return n, errors.Join(err, dst.Close(), dec.Wait(), enc.Wait())
}

func busy(ctx context.Context, path string) (bool, error) {
	cmd := exec.CommandContext(ctx, "lsof", "-t", "--", path)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	data, err := cmd.Output()
	if len(data) > 0 {
		return true, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 && stderr.Len() == 0 {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("cannot check open files with lsof: %w %s", err, stderr.String())
	}
	return false, nil
}

// Codex can hold a thread lock while the rollout itself is closed.
func writerLock(path string) bool {
	name := filepath.Base(path)
	for dir := filepath.Dir(path); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if filepath.Base(dir) != "sessions" {
			continue
		}
		locks := filepath.Join(filepath.Dir(dir), "thread-writer-locks")
		entries, err := os.ReadDir(locks)
		if err != nil {
			return !os.IsNotExist(err)
		}
		for _, e := range entries {
			id, ok := strings.CutSuffix(e.Name(), ".lock")
			if ok && len(id) == 36 && strings.Contains(name, id) {
				return true
			}
		}
		break
	}
	return false
}

func unchanged(path string, info os.FileInfo) bool {
	cur, err := os.Lstat(path)
	return err == nil && os.SameFile(info, cur) && cur.Size() == info.Size() && cur.ModTime() == info.ModTime()
}

// Process previews changes when backup is empty. Otherwise check for open
// writers and replace only smaller, complete transcripts.
// Keep an independent byte-for-byte backup even if publication fails.
func Process(ctx context.Context, path, agent string, cutoff time.Time, backup string) (Result, error) {
	r := Result{Path: path}
	info, err := os.Lstat(path)
	if err != nil {
		return r, err
	}
	if !info.Mode().IsRegular() || !info.ModTime().Before(cutoff) {
		r.Skipped = "recent or non-regular"
		return r, nil
	}
	if agent == "codex" && writerLock(path) {
		r.Skipped = "thread locked"
		return r, nil
	}
	r.Before = info.Size()
	r.After = r.Before
	in, err := os.Open(path)
	if err != nil {
		return r, err
	}
	defer in.Close()
	var count counter
	var out io.Writer = &count
	var tmp *os.File
	if backup != "" {
		tmp, err = os.CreateTemp(filepath.Dir(path), ".venik-*")
		if err != nil {
			return r, err
		}
		defer os.Remove(tmp.Name())
		defer tmp.Close()
		out = io.MultiWriter(tmp, &count)
	}
	r.Images, err = convert(ctx, in, out, agent, strings.HasSuffix(path, ".zst"))
	if errors.Is(err, errInvalid) {
		r.Skipped = err.Error()
		return r, nil
	}
	if err != nil {
		return r, err
	}
	if r.Images == 0 {
		return r, nil
	}
	if int64(count) >= r.Before {
		r.Skipped = "no savings"
		return r, nil
	}
	r.After = int64(count)
	if backup == "" {
		return r, nil
	}
	if err = tmp.Sync(); err != nil {
		return r, err
	}
	if err = tmp.Close(); err != nil {
		return r, err
	}
	if err = in.Close(); err != nil {
		return r, err
	}
	open, err := busy(ctx, path)
	if err != nil {
		return r, err
	}
	if open || !unchanged(path, info) {
		r.Skipped = "open or changed"
		r.After = r.Before
		return r, nil
	}
	// A fixed exclusive name prevents overwriting an earlier backup.
	if err = os.MkdirAll(filepath.Dir(backup), 0700); err != nil {
		return r, err
	}
	if err = backupFile(path, backup); err != nil {
		return r, err
	}
	r.Backup = backup
	if err = os.Chtimes(tmp.Name(), info.ModTime(), info.ModTime()); err != nil {
		return r, err
	}
	if err = ctx.Err(); err != nil {
		return r, err
	}
	if !unchanged(path, info) || agent == "codex" && writerLock(path) {
		return r, fmt.Errorf("session changed during backup")
	}
	return r, os.Rename(tmp.Name(), path)
}

func backupFile(src, dest string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, in)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		os.Remove(dest)
	}
	return err
}
