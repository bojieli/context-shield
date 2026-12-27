package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

const (
	auditMaxBytes   = 5 << 20
	auditBackups    = 3
	auditLockBudget = 150 * time.Millisecond
)

// AuditRecord excludes prompts, tool arguments, and raw errors. Content is
// opt-in and limited to flagged responses. Reason must be a fixed code.
type AuditRecord struct {
	Thresholds     map[string]float64 `json:"thresholds,omitempty"`
	Timestamp      time.Time          `json:"timestamp"`
	Client         string             `json:"client"`
	Event          string             `json:"event"`
	Tool           string             `json:"tool,omitempty"`
	SessionID      string             `json:"session_id,omitempty"`
	ToolUseID      string             `json:"tool_use_id,omitempty"`
	Decision       Verdict            `json:"decision"`
	Action         string             `json:"action,omitempty"`
	TriggeredRules []string           `json:"triggered_rules,omitempty"`
	Scores         map[string]float64 `json:"scores,omitempty"`
	Threshold      float64            `json:"threshold,omitempty"`
	Model          string             `json:"model,omitempty"`
	LatencyMS      int64              `json:"latency_ms"`
	Cached         bool               `json:"cached"`
	Reason         string             `json:"reason,omitempty"`
	Content        string             `json:"content,omitempty"`
}

func auditPath() string {
	return filepath.Join(filepath.Dir(socket()), "audit.jsonl")
}

func openAuditFile(path string, flags int) (*os.File, error) {
	f, err := os.OpenFile(path, flags|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil {
		st := info.Sys().(*syscall.Stat_t)
		if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || int(st.Uid) != os.Getuid() || st.Nlink != 1 {
			err = errors.New("expected a private regular audit file owned by the current user")
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// Hold a separate file lock across rotation and append, since every hook can
// run in a different process and the active log's inode changes at rotation.
func lockAudit(path string) (*os.File, error) {
	f, err := openAuditFile(path+".lock", os.O_CREATE|os.O_RDWR)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(auditLockBudget)
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(deadline) {
			f.Close()
			return nil, err
		}
		time.Sleep(time.Millisecond)
	}
}

func rotateAudit(path string) error {
	for i := auditBackups; i > 0; i-- {
		src := path
		if i > 1 {
			src += "." + strconv.Itoa(i-1)
		}
		if err := os.Rename(src, path+"."+strconv.Itoa(i)); err != nil && !(i > 1 && os.IsNotExist(err)) {
			return err
		}
	}
	return nil
}

func writeAudit(r AuditRecord) error {
	if os.Getenv("CONTEXT_SHIELD_AUDIT") == "off" {
		return nil
	}
	if r.Decision != Replace || os.Getenv("CONTEXT_SHIELD_LOG_CONTENT") != "1" {
		r.Content = ""
	}
	if r.Timestamp.IsZero() {
		r.Timestamp = time.Now().UTC()
	}
	line, err := json.Marshal(r)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if len(line) > auditMaxBytes {
		return errors.New("audit record too large")
	}
	if err = privateDir(); err != nil {
		return err
	}
	path := auditPath()
	lock, err := lockAudit(path)
	if err != nil {
		return err
	}
	defer lock.Close()
	f, err := openAuditFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	if st.Size()+int64(len(line)) > auditMaxBytes {
		if err = f.Close(); err != nil {
			return err
		}
		if err = rotateAudit(path); err != nil {
			return err
		}
		f, err = openAuditFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_APPEND)
		if err != nil {
			return err
		}
	}
	_, err = f.Write(line)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}
