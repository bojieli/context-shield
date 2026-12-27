package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func appendLogFixture(t *testing.T, path string, data []byte) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write(data); err != nil {
		t.Error(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLogQueries(t *testing.T) {
	t.Setenv("CONTEXT_SHIELD_SOCKET", filepath.Join(t.TempDir(), "s"))
	path := auditPath()
	write := func(file string, action string, v Verdict) {
		r := AuditRecord{Timestamp: time.Now(), Client: "codex", Event: "PostToolUse", Tool: "Bash\x1b[31m\n", Action: action, Decision: v, Content: "PRIVATE\nOUTPUT", Threshold: 0.5, Scores: map[string]float64{"z": 0.9, "a": 0.1}, TriggeredRules: []string{"z"}}
		line, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		appendLogFixture(t, file, append(line, '\n'))
	}
	write(path+".1", "replace", Replace)
	write(path+".1", "retry", Replace)
	write(path, "replace", Replace)
	write(path, "allow", Pass)
	write(path, "allow_after_retry", Replace)
	write(path, "fail_open", Unavailable)
	o := logOptions{last: 2, blocked: true}
	var out bytes.Buffer
	run := func() string {
		out.Reset()
		if err := o.run(context.Background(), &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	s := run()
	lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], " retry ") || !strings.Contains(lines[1], " replace ") || !strings.Contains(s, "triggered=z  threshold=0.5  a=0.1  z=0.9") || strings.Contains(s, "PRIVATE") || strings.Contains(s, "\x1b") {
		t.Fatal(s)
	}
	o.asJSON = true
	s = run()
	if strings.Contains(s, "PRIVATE") || strings.Contains(s, "\"content\"") || strings.Count(s, "\n") != 2 {
		t.Fatal(s)
	}
	o.content = true
	if !strings.Contains(run(), "PRIVATE") {
		t.Fatal("opt-in content missing")
	}
	o.blocked = false
	o.last = 1
	if !strings.Contains(run(), "fail_open") {
		t.Fatal("last result missing")
	}
	o.last = 0
	if run() != "" {
		t.Fatal("expected no historical results")
	}
	if logs([]string{"--last", "-1"}) == nil {
		t.Fatal("accepted a negative count")
	}
}

func TestLogFollowCursor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	var seen []string
	var cursor logCursor
	read := func() {
		err := cursor.read(path, func(r AuditRecord) error { seen = append(seen, r.Tool); return nil })
		if err != nil {
			t.Fatal(err)
		}
	}
	read()
	appendLogFixture(t, path, []byte("invalid\n"+`{"decision":"pass","tool":"first"}`+"\n"+`{"decision":"pass",`))
	read()
	if len(seen) != 1 {
		t.Fatal(seen)
	}
	appendLogFixture(t, path, []byte(`"tool":"second"}`+"\n"))
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	appendLogFixture(t, path, []byte(`{"decision":"pass","tool":"third"}`+"\n"))
	read()
	read()
	if strings.Join(seen, ",") != "first,second,third" {
		t.Fatal(seen)
	}
}
