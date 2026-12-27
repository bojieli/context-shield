package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func setupAuditStorage(t *testing.T) string {
	t.Helper()
	t.Setenv("CONTEXT_SHIELD_AUDIT", "")
	t.Setenv("CONTEXT_SHIELD_LOG_CONTENT", "")
	t.Setenv("CONTEXT_SHIELD_SOCKET", filepath.Join(t.TempDir(), "private", "guard.sock"))
	return auditPath()
}

func readPrivateAudit(t *testing.T, path string) []byte {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		t.Fatalf("unexpected audit file permissions %v", info.Mode())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestAuditStoragePrivacy(t *testing.T) {
	path := setupAuditStorage(t)
	record := AuditRecord{Client: "codex", Event: "PostToolUse", Tool: "Bash", Decision: Replace, Action: "replace", Scores: map[string]float64{"example": 0.71}, TriggeredRules: []string{"example"}, Threshold: 0.5, Content: "PRIVATE\nPAYLOAD"}
	t.Setenv("CONTEXT_SHIELD_AUDIT", "off")
	if err := writeAudit(record); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatal("disabled logging created files")
	}
	t.Setenv("CONTEXT_SHIELD_AUDIT", "")
	if err := writeAudit(record); err != nil {
		t.Fatal(err)
	}
	data := readPrivateAudit(t, path)
	if bytes.Contains(data, []byte("PRIVATE")) || bytes.Contains(data, []byte(`"content"`)) {
		t.Fatal("raw content logged without opt-in")
	}
	var got AuditRecord
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Timestamp.IsZero() || got.Action != "replace" || got.Scores["example"] != 0.71 {
		t.Fatal("missing audit metadata")
	}
	t.Setenv("CONTEXT_SHIELD_LOG_CONTENT", "1")
	for _, v := range []Verdict{Pass, Unavailable, Replace} {
		record.Decision = v
		if err := writeAudit(record); err != nil {
			t.Fatal(err)
		}
	}
	data = readPrivateAudit(t, path)
	lines := bytes.Split(bytes.TrimSpace(data), []byte("\n"))
	if len(lines) != 4 || bytes.Count(data, []byte("PRIVATE")) != 1 {
		t.Fatal("opt-in logging must retain only flagged output in a single record")
	}
	if err := json.Unmarshal(lines[3], &got); err != nil || got.Content != record.Content {
		t.Fatal("wrong record retained")
	}
}

func TestAuditStorageRotation(t *testing.T) {
	path := setupAuditStorage(t)
	for n := 0; n <= auditBackups+1; n++ {
		if n > 0 {
			// Fill with a sparse tail to exercise the real byte limit cheaply.
			if err := os.Truncate(path, auditMaxBytes-1); err != nil {
				t.Fatal(err)
			}
		}
		if err := writeAudit(AuditRecord{ToolUseID: strconv.Itoa(n)}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i <= auditBackups; i++ {
		name := path
		if i > 0 {
			name += "." + strconv.Itoa(i)
		}
		data := readPrivateAudit(t, name)
		if len(data) > auditMaxBytes {
			t.Fatal("audit size exceeded")
		}
		var got AuditRecord
		if err := json.Unmarshal(bytes.SplitN(data, []byte("\n"), 2)[0], &got); err != nil {
			t.Fatal(err)
		}
		if got.ToolUseID != strconv.Itoa(auditBackups+1-i) {
			t.Fatal("rotation order")
		}
	}
	if _, err := os.Stat(path + "." + strconv.Itoa(auditBackups+1)); !os.IsNotExist(err) {
		t.Fatal("unexpected backup")
	}
}

func TestAuditStorageConcurrency(t *testing.T) {
	path := setupAuditStorage(t)
	const count = 24
	done := make(chan error, count)
	for n := range count {
		go func() { done <- writeAudit(AuditRecord{ToolUseID: strconv.Itoa(n)}) }()
	}
	for range count {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	data := readPrivateAudit(t, path)
	ids := map[string]bool{}
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		var r AuditRecord
		if err := json.Unmarshal(line, &r); err != nil {
			t.Fatal(err)
		}
		ids[r.ToolUseID] = true
	}
	if len(ids) != count {
		t.Fatal("lost audit entries")
	}
}

func TestAuditStorageLockTimeout(t *testing.T) {
	path := setupAuditStorage(t)
	if err := privateDir(); err != nil {
		t.Fatal(err)
	}
	lock, err := lockAudit(path)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	start := time.Now()
	if err := writeAudit(AuditRecord{}); err == nil {
		t.Fatal("ignored existing writer")
	}
	if time.Since(start) > time.Second {
		t.Fatal("lock wait exceeded budget")
	}
}

func TestAuditStorageRejectsUnsafeFiles(t *testing.T) {
	path := setupAuditStorage(t)
	if err := privateDir(); err != nil {
		t.Fatal(err)
	}
	target := path + ".target"
	if err := os.WriteFile(target, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, link := range []func(string, string) error{os.Symlink, os.Link} {
		if err := link(target, path); err != nil {
			t.Fatal(err)
		}
		if err := writeAudit(AuditRecord{}); err == nil {
			t.Fatal("accepted link")
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if string(readPrivateAudit(t, target)) != "untouched" {
		t.Fatal("modified link target")
	}
	if err := os.Rename(target, path); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if err := writeAudit(AuditRecord{}); err == nil {
		t.Fatal("accepted world-readable log")
	}
}
