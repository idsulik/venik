package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestSessionCommands(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	p := filepath.Join(home, "projects", "project", "session.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	data := []byte(`{"type":"user","message":{"content":[{"type":"text","text":"keep me"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAAA"}}]}}`)
	if err := os.WriteFile(p, data, 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) error {
		cmd := newSessionsCmd("claude")
		cmd.SetArgs(append(args, "--json"))
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		if err := cmd.Execute(); err != nil {
			return err
		}
		var report struct {
			Images int `json:"image_blocks"`
		}
		if err := json.Unmarshal(buf.Bytes(), &report); err != nil || report.Images != 1 {
			t.Fatalf("%v: %s", err, buf.String())
		}
		return nil
	}
	for _, args := range [][]string{{"analyze"}, {"strip-images"}, {"strip-images", "--dry-run"}} {
		if err := run(args...); err != nil {
			t.Fatal(err)
		}
	}
	if run("strip-images", "--apply", "--dry-run") == nil || run("strip-images", "--apply", "--older-than", "1m") == nil {
		t.Fatal("unsafe flags accepted")
	}
	if got, _ := os.ReadFile(p); !bytes.Equal(got, data) {
		t.Fatal("preview modified history")
	}
	if _, err := exec.LookPath("lsof"); err != nil {
		t.Skip("no lsof")
	}
	dir := t.TempDir()
	if err := run("strip-images", "--apply", "--backup-dir", dir); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "claude", "project", "session.jsonl.venik.bak")); !bytes.Equal(got, data) {
		t.Fatal("missing or incorrect backup")
	}
	if got, _ := os.ReadFile(p); !bytes.Contains(got, []byte("keep me")) || bytes.Contains(got, []byte("AAAA")) {
		t.Fatal("incorrect transcript")
	}
}
