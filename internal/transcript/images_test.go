package transcript

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sample = `{"type":"response_item","payload":{"type":"message","role":"user","id":9007199254740993,"content":[{"type":"input_text","text":"data:image/png;base64,KEEP"},{"type":"input_image","image_url":"data:image/png;base64,REMOVE"},{"type":"input_image","image_url":"https://example.com/image"}]}}` + "\n"

func TestBlocks(t *testing.T) {
	for _, tc := range []struct {
		agent, input string
		want         int
	}{
		{"codex", sample, 1},
		{"codex", `{"type":"compacted","payload":{"replacement_history":[{"type":"custom_tool_call_output","output":[{"type":"input_image","image_url":"data:image/png;base64,REMOVE"}]}]}}`, 1},
		{"codex", `{"type":"event_msg","payload":{"type":"user_message","images":["data:image/png;base64,REMOVE","keep"]}}`, 1},
		{"claude", `{"type":"user","message":{"content":[{"type":"tool_result","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"REMOVE"}}]}]},"toolUseResult":{"type":"image","file":{"base64":"REMOVE"}}}`, 2},
		{"claude", `{"message":{"content":[{"type":"tool_use","input":{"type":"image","source":{"type":"base64","data":"KEEP"}}}]}}`, 0},
	} {
		var out, again bytes.Buffer
		n, err := transform(strings.NewReader(tc.input), &out, tc.agent)
		if err != nil || n != tc.want || strings.Contains(out.String(), "REMOVE") {
			t.Fatal(n, err, out.String())
		}
		if tc.input == sample {
			for _, part := range []string{"9007199254740993", "data:image/png;base64,KEEP", "https://example.com/image", "[image removed]"} {
				if !strings.Contains(out.String(), part) {
					t.Fatal(out.String())
				}
			}
		}
		if n, err := transform(bytes.NewReader(out.Bytes()), &again, tc.agent); err != nil || n != 0 || !bytes.Equal(again.Bytes(), out.Bytes()) {
			t.Fatal("not idempotent")
		}
	}
}

func TestFiles(t *testing.T) {
	for _, ext := range []string{".jsonl", ".jsonl.zst"} {
		t.Run(ext, func(t *testing.T) {
			ctx := context.Background()
			p := filepath.Join(t.TempDir(), "rollout"+ext)
			original := []byte(strings.Replace(sample, "REMOVE", strings.Repeat("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/", 1100), 1))
			if ext == ".jsonl.zst" {
				if _, err := exec.LookPath("zstd"); err != nil {
					t.Skip("no zstd")
				}
				c := exec.Command("zstd", "-qc")
				c.Stdin = bytes.NewReader(original)
				var err error
				original, err = c.Output()
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(p, original, 0600); err != nil {
				t.Fatal(err)
			}
			cutoff := time.Now().Add(time.Hour)
			preview, err := Process(ctx, p, "codex", cutoff, "")
			if err != nil || preview.Images != 1 || preview.After >= preview.Before {
				t.Fatal(preview, err)
			}
			if got, _ := os.ReadFile(p); !bytes.Equal(got, original) {
				t.Fatal("preview modified file")
			}
			if _, err := exec.LookPath("lsof"); err != nil {
				t.Skip("no lsof")
			}
			applied, err := Process(ctx, p, "codex", cutoff, p+".venik.bak")
			if err != nil || applied.Backup == "" || applied.After != preview.After {
				t.Fatal(applied, err)
			}
			if got, _ := os.ReadFile(applied.Backup); !bytes.Equal(got, original) {
				t.Fatal("backup differs")
			}
			if r, err := Process(ctx, p, "codex", cutoff, p+".venik.bak"); err != nil || r.Images != 0 {
				t.Fatal(r, err)
			}
		})
	}
}

func TestSkip(t *testing.T) {
	root := t.TempDir()
	id := "12345678-1234-1234-1234-123456789012"
	p := filepath.Join(root, "sessions", "rollout-"+id+".jsonl")
	lock := filepath.Join(root, "thread-writer-locks", id+".lock")
	for _, file := range []string{p, lock} {
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
	}
	initial := []byte(sample + "{")
	if err := os.WriteFile(p, initial, 0600); err != nil {
		t.Fatal(err)
	}
	for i, reason := range []string{"recent", "invalid", "thread locked"} {
		cutoff := time.Now().Add(time.Hour)
		if i == 0 {
			cutoff = time.Time{}
		}
		if i == 2 {
			if err := os.WriteFile(lock, nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		r, err := Process(context.Background(), p, "codex", cutoff, p+".venik.bak")
		if err != nil || !strings.Contains(r.Skipped, reason) || r.Backup != "" {
			t.Fatal(r, err)
		}
		if got, _ := os.ReadFile(p); !bytes.Equal(got, initial) {
			t.Fatal("modified skipped file")
		}
	}
}
