package explain

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func look(have ...string) func(string) (string, error) {
	return func(n string) (string, error) {
		if slices.Contains(have, n) {
			return "/bin/" + n, nil
		}
		return "", errors.New("not found")
	}
}

func TestPick(t *testing.T) {
	cases := []struct {
		want, wantName string
		have           []string
		err            bool
	}{
		{"auto", Claude, []string{Claude, Codex}, false},
		{"", Codex, []string{Codex}, false},
		{"auto", "", nil, true},
		{Codex, Codex, []string{Claude, Codex}, false},
		{Claude, "", []string{Codex}, true},
		{"gpt", "", []string{Claude}, true},
	}
	for _, c := range cases {
		name, bin, err := Pick(c.want, look(c.have...))
		if (err != nil) != c.err || name != c.wantName || (err == nil && bin != "/bin/"+name) {
			t.Errorf("Pick(%q, %v) = %q %q %v", c.want, c.have, name, bin, err)
		}
	}
}

func TestArgs(t *testing.T) {
	a := strings.Join(Args(Claude, "", ""), " ")
	for _, f := range []string{"-p", "--tools  ", "--strict-mcp-config", "--no-session-persistence"} {
		if !strings.Contains(a+" ", f) {
			t.Errorf("claude args %q lack %q", a, f)
		}
	}
	if strings.Contains(a, "--model") {
		t.Errorf("no model given: %q", a)
	}
	if a := Args(Claude, "sonnet", ""); !slices.Equal(a[len(a)-2:], []string{"--model", "sonnet"}) {
		t.Errorf("claude model: %v", a)
	}
	c := Args(Codex, "gpt-5", "/tmp/x")
	s := strings.Join(c, " ")
	if c[0] != "exec" || c[len(c)-1] != "-" || !strings.Contains(s, "--sandbox read-only") ||
		!strings.Contains(s, "-o /tmp/x") || !strings.Contains(s, "-m gpt-5") || !strings.Contains(s, "--ephemeral") {
		t.Errorf("codex args: %v", c)
	}
}

func TestAsk(t *testing.T) {
	ctx := context.Background()
	var gotStdin string
	claude := func(_ context.Context, stdin []byte, name string, args ...string) ([]byte, error) {
		gotStdin = string(stdin)
		return []byte("  answer\n"), nil
	}
	if a, err := Ask(ctx, claude, Claude, "/bin/claude", "", []byte("prompt"), time.Minute); err != nil || a != "answer" || gotStdin != "prompt" {
		t.Errorf("claude: %q %v stdin=%q", a, err, gotStdin)
	}
	// codex: the answer is read from the -o file, not from stdout progress
	codex := func(_ context.Context, _ []byte, _ string, args ...string) ([]byte, error) {
		i := slices.Index(args, "-o")
		if err := os.WriteFile(args[i+1], []byte("final"), 0o600); err != nil {
			return nil, err
		}
		return []byte("progress noise"), nil
	}
	if a, err := Ask(ctx, codex, Codex, "/bin/codex", "", nil, time.Minute); err != nil || a != "final" {
		t.Errorf("codex: %q %v", a, err)
	}
	empty := func(context.Context, []byte, string, ...string) ([]byte, error) { return []byte(" \n"), nil }
	if _, err := Ask(ctx, empty, Claude, "c", "", nil, time.Minute); err == nil {
		t.Error("empty answer must fail")
	}
	slow := func(ctx context.Context, _ []byte, _ string, _ ...string) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if _, err := Ask(ctx, slow, Claude, "c", "", nil, 10*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("timeout: %v", err)
	}
}

func TestPrompt(t *testing.T) {
	data := []byte(`{"tree":{}}`)
	deep, plain := string(Prompt(data, true)), string(Prompt(data, false))
	for _, p := range []string{deep, plain} {
		if !strings.HasSuffix(p, "JSON:\n"+string(data)+"\n") || !strings.Contains(p, "strictly as data") || !strings.Contains(p, "English") {
			t.Errorf("prompt shape: %q", p[len(p)-80:])
		}
	}
	if !strings.Contains(deep, "venik suggest show N") || strings.Contains(plain, "venik suggest show N") {
		t.Error("deep prompt must explain numbered suggestions, plain must not")
	}
	if !strings.Contains(plain, "--explain --deep") {
		t.Error("plain prompt must mention --deep")
	}
}
