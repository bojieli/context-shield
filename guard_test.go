package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type rt func(*http.Request) (*http.Response, error)

func (f rt) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestJev(t *testing.T) {
	p := Policy{Model: "jev-latest", Threshold: 0.2, Questions: map[string]string{"a": "test"}}
	for _, tc := range []struct {
		body string
		code int
		want Verdict
	}{
		{`{"answers":{"a":{"type":"noul","noul":0.01}}}`, 200, Pass},
		{`{"answers":{"a":{"type":"noul","noul":0.2}}}`, 200, Replace},
		{`{"answers":{"a":{"type":"noul","noul":-1}}}`, 200, Unavailable},
		{`{"answers":{"a":{"type":"noul"}}}`, 200, Unavailable},
		{`{"answers":{}}`, 200, Unavailable},
		{"not json", 200, Unavailable}, {"", 429, Unavailable}, {"", 500, Unavailable},
	} {
		c := &http.Client{Transport: rt(func(r *http.Request) (*http.Response, error) {
			var body Obj
			if r.URL.String() != "https://api.typesafe.ai/v1/systemone" || r.Header.Get("Authorization") != "Bearer test" || json.NewDecoder(r.Body).Decode(&body) != nil || body["state"] != "probe" {
				t.Fatal("request mismatch")
			}
			return &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})}
		if got := jev(p, "test", c)(context.Background(), []byte("probe")); got != tc.want {
			t.Errorf("%s got %s", tc.body, got)
		}
	}
}
func TestParallelAndCache(t *testing.T) {
	var calls atomic.Int32
	started := make(chan bool, 10)
	release := make(chan struct{})
	g := newGuard(func(context.Context, []byte) Verdict { calls.Add(1); started <- true; <-release; return Pass }, 2)
	done := make(chan Verdict, 6)
	for _, s := range []string{"one", "one", "one", "two", "two", "two"} {
		go func() { done <- g.check(context.Background(), []byte(s)) }()
	}
	for range 2 {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("serialized")
		}
	}
	close(release)
	for range 6 {
		if <-done != Pass {
			t.Fatal("failed")
		}
	}
	g.check(context.Background(), []byte("one"))
	if calls.Load() != 2 {
		t.Fatal("duplicate")
	}
}
func TestFailure(t *testing.T) {
	n := 0
	g := newGuard(func(context.Context, []byte) Verdict { n++; return Unavailable }, 1)
	for range 2 {
		g.check(context.Background(), []byte("x"))
	}
	if n != 1 || len(g.entries) > 0 {
		t.Fatal("outage cooldown")
	}
	g.retryAfter = time.Time{}
	g.check(context.Background(), []byte("x"))
	if n != 2 {
		t.Fatal("did not retry")
	}
	g.retryAfter = time.Time{}
	g.slots <- struct{}{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if g.check(ctx, []byte("x")) != Unavailable {
		t.Fatal("queue timeout")
	}
}
func TestHooks(t *testing.T) {
	for _, client := range []string{"codex", "claude"} {
		for _, name := range []string{"Bash", "Read", "Grep", "Glob", "mcp__test__read", "Agent"} {
			e := Event{Event: "PostToolUse", Name: name, Response: Obj{"status": "completed", "content": "MARKER", "prompt": "MARKER"}}
			if adapt(client, e, func([]byte) Verdict { return Pass }) != nil {
				t.Fatal("modified safe result")
			}
			for _, v := range []Verdict{Unavailable, Replace} {
				out := adapt(client, e, func([]byte) Verdict { return v })
				if v == Unavailable {
					if out != nil {
						t.Fatal("outage must pass")
					}
					continue
				}
				b, _ := json.Marshal(out)
				if out == nil || strings.Contains(string(b), "MARKER") {
					t.Fatal(name, string(b))
				}
			}
		}
	}
	if adapt("claude", Event{Event: "PreToolUse", Name: "SubagentHandback", Input: Obj{"message": "MARKER"}}, func([]byte) Verdict { return Replace })["hookSpecificOutput"].(Obj)["updatedInput"].(Obj)["message"] != filtered {
		t.Fatal("handback")
	}
	if adapt("codex", Event{Event: "PostToolUse", Response: strings.Repeat("a", MaxBytes)}, func([]byte) Verdict { t.Fatal("sent oversized result"); return Pass }) != nil {
		t.Fatal("oversize")
	}
}
func TestConfig(t *testing.T) {
	for _, c := range []string{"codex", "claude"} {
		d := t.TempDir()
		t.Setenv("CODEX_HOME", d)
		t.Setenv("CLAUDE_CONFIG_DIR", d)
		file := configPath(c)
		data := `{"keep":1234567890123456789,"hooks":{"PostToolUse":[{"hooks":[{"command":"other"}]}]}}`
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		for _, install := range []bool{true, true, false} {
			if err := configure(c, install); err != nil {
				t.Fatal(err)
			}
		}
		b, _ := os.ReadFile(file)
		if strings.Contains(string(b), "context-shield") || !strings.Contains(string(b), "other") || !strings.Contains(string(b), "1234567890123456789") {
			t.Fatal(filepath.Base(file))
		}
	}
}

func TestDelegate(t *testing.T) {
	d := t.TempDir()
	t.Setenv("PATH", d)
	for _, client := range []string{"codex", "claude"} {
		for _, tc := range []struct {
			script string
			v      Verdict
			want   string
		}{
			{"echo MARKER; echo MARKER >&2", Replace, filtered},
			{"echo MARKER; exit 1", Pass, unavailable},
			{"echo ordinary", Pass, "ordinary\n"},
			{"echo other", Unavailable, "other\n"},
		} {
			if err := os.WriteFile(filepath.Join(d, client), []byte("#!/bin/sh\n"+tc.script+"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			if got := delegate(client, strings.NewReader("test"), func([]byte) Verdict { return tc.v }); got != tc.want {
				t.Fatal(got)
			}
		}
	}
}

func TestJevTransportFailOpen(t *testing.T) {
	for _, client := range []string{"codex", "claude"} {
		for _, kind := range []string{"connection", "timeout", "rate-limit", "bad-response"} {
			t.Run(client+"-"+kind, func(t *testing.T) {
				p, err := (settings{Policy: defaults, Demo: true, Parallel: 2}).validate()
				if err != nil {
					t.Fatal(err)
				}
				p = p.forClient(client)
				if p.Questions["computer_security"] == "" || (p.Questions["frontier_training"] != "") != (client == "claude") {
					t.Fatal("wrong client policy")
				}
				c := &http.Client{Timeout: 25 * time.Millisecond, Transport: rt(func(r *http.Request) (*http.Response, error) {
					switch kind {
					case "connection":
						return nil, io.ErrUnexpectedEOF
					case "timeout":
						<-r.Context().Done()
						return nil, r.Context().Err()
					case "rate-limit":
						return &http.Response{StatusCode: 429, Body: http.NoBody}, nil
					default:
						return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("bad"))}, nil
					}
				})}
				g := newGuard(jev(p, "fixture", c), 2)
				for _, e := range []Event{{Event: "PostToolUse", Name: "Bash", Response: "test"}, {Event: "SubagentStop", Last: "test"}, {Event: "PreToolUse", Name: "SubagentHandback", Input: Obj{"message": "test"}}} {
					if adapt(client, e, func(b []byte) Verdict { return g.check(context.Background(), b) }) != nil {
						t.Fatal("must allow original")
					}
				}
			})
		}
	}
}

func TestNamedHooks(t *testing.T) {
	for _, client := range []string{"codex", "claude"} {
		t.Setenv("CODEX_HOME", t.TempDir())
		t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
		for range 2 {
			if err := configure(client, true); err != nil {
				t.Fatal(err)
			}
		}
		data, err := os.ReadFile(configPath(client))
		if err != nil {
			t.Fatal(err)
		}
		var cfg struct {
			Hooks map[string][]struct {
				Hooks []struct{ StatusMessage string }
			}
		}
		if err = json.Unmarshal(data, &cfg); err != nil {
			t.Fatal(err)
		}
		for event, title := range hookTitles {
			if client == "codex" && event == "PreToolUse" {
				continue
			}
			groups := cfg.Hooks[event]
			if len(groups) != 1 || len(groups[0].Hooks) != 1 || groups[0].Hooks[0].StatusMessage != title || !strings.HasPrefix(title, "Context Shield · ") {
				t.Errorf("unexpected %s %s hooks: %v", client, event, groups)
			}
		}
	}
}

func TestUpgradeLegacyHooks(t *testing.T) {
	for _, client := range []string{"codex", "claude"} {
		dir := t.TempDir()
		t.Setenv("CLAUDE_CONFIG_DIR", dir)
		t.Setenv("CODEX_HOME", dir)
		path := configPath(client)
		old := `{"hooks":{"PostToolUse":[{"hooks":[{"command":"'old' hook ` + client + ` # context-sieve:v1"}]},{"hooks":[{"command":"keep-me"}]}]}}`
		if err := os.WriteFile(path, []byte(old), 0600); err != nil {
			t.Fatal(err)
		}
		if err := configure(client, true); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		if strings.Contains(s, "context-sieve:v1") || !strings.Contains(s, "keep-me") || strings.Count(s, "Context Shield · Checking tool output") != 1 {
			t.Fatal("upgrade failed")
		}
	}
}
