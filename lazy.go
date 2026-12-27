package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// The settings live beside the socket, so separate sockets never share keys.
type settings struct {
	Key      string          `json:"api_key,omitempty"`
	Policy   json.RawMessage `json:"policy"`
	Parallel int             `json:"parallel"`
	Demo     bool            `json:"demo,omitempty"`
	Idle     time.Duration   `json:"idle_ns"`
}

func privateDir() error {
	dir := filepath.Dir(socket())
	if !filepath.IsAbs(socket()) {
		return errors.New("use an absolute socket path")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 || int(st.Sys().(*syscall.Stat_t).Uid) != os.Getuid() {
		return errors.New("socket directory must be private and owned by current user")
	}
	return nil
}
func (cfg settings) validate() (Policy, error) {
	var p Policy
	if cfg.Parallel < 1 || cfg.Parallel > 256 || cfg.Idle < 0 || (!cfg.Demo && cfg.Key == "") || json.Unmarshal(cfg.Policy, &p) != nil || p.Threshold <= 0 || p.Threshold > 1 || len(p.Questions) == 0 || p.Model == "" {
		return p, invalid
	}
	for id, q := range p.Questions {
		if id == "" || strings.TrimSpace(q) == "" {
			return p, invalid
		}
	}
	for client, questions := range p.Extra {
		if client != "codex" && client != "claude" {
			return p, invalid
		}
		for k, q := range questions {
			if k == "" || p.Questions[k] != "" || strings.TrimSpace(q) == "" {
				return p, invalid
			}
		}
	}
	for id, limit := range p.Thresholds {
		if limit <= 0 || limit > 1 || (p.Questions[id] == "" && p.Extra["codex"][id] == "" && p.Extra["claude"][id] == "") {
			return p, invalid
		}
	}
	return p, nil
}
func options(name string, args []string) (settings, error) {
	cfg := settings{Policy: defaults}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	path := fs.String("policy", "", "JSON policy file")
	fs.IntVar(&cfg.Parallel, "parallel", 16, "max simultaneous Jev requests")
	fs.BoolVar(&cfg.Demo, "demo", false, "synthetic tests only, no real moderation")
	if name == "init" {
		fs.DurationVar(&cfg.Idle, "idle", 30*time.Minute, "idle lifetime, 0 disables")
	}
	if err := fs.Parse(args); err != nil {
		return cfg, err
	}
	if fs.NArg() != 0 {
		return cfg, errors.New("unexpected arguments")
	}
	if *path != "" {
		var err error
		cfg.Policy, err = os.ReadFile(*path)
		if err != nil {
			return cfg, err
		}
	}
	if !cfg.Demo {
		cfg.Key = strings.TrimSpace(os.Getenv("TYPESAFE_API_KEY"))
		if cfg.Key == "" && name == "init" {
			st, err := os.Stdin.Stat()
			if err == nil && st.Mode()&os.ModeCharDevice == 0 {
				b, err := io.ReadAll(io.LimitReader(os.Stdin, 8192))
				if err != nil {
					return cfg, err
				}
				cfg.Key = strings.TrimSpace(string(b))
			}
		}
	}
	_, err := cfg.validate()
	return cfg, err
}
func configureLazy(args []string) error {
	cfg, err := options("init", args)
	if err != nil {
		return err
	}
	if err = privateDir(); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(socket()), ".settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(cfg)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), socket()+".json"); err != nil {
		return err
	}
	if cfg.Demo {
		fmt.Fprintln(os.Stderr, "DEMO only: no real moderation")
	}
	fmt.Println("Lazy start configured. Settings apply at next launch.")
	_ = os.Remove(socket() + ".failed")
	return stopManaged()
}
func readSettings() (settings, error) {
	var cfg settings
	path := socket() + ".json"
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		cfg = settings{Key: strings.TrimSpace(os.Getenv("TYPESAFE_API_KEY")), Policy: defaults, Parallel: 16, Idle: 30 * time.Minute}
		_, err = cfg.validate()
		return cfg, err
	}
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || int(st.Sys().(*syscall.Stat_t).Uid) != os.Getuid() {
		return cfg, invalid
	}
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &cfg) != nil {
		return cfg, invalid
	}
	_, err = cfg.validate()
	return cfg, err
}

// Use a kernel-owned record lock for worker identity. Never trust a saved PID.
// The foreground server only takes the original singleton flock.
func claim(token string) (*os.File, error) {
	f, err := os.OpenFile(socket()+".owner", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.FcntlFlock(f.Fd(), syscall.F_SETLK, &syscall.Flock_t{Type: syscall.F_WRLCK}); err == nil {
		_, err = f.WriteAt([]byte(token), 0)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
func owner(f *os.File) int {
	lk := syscall.Flock_t{Type: syscall.F_WRLCK}
	if syscall.FcntlFlock(f.Fd(), syscall.F_GETLK, &lk) != nil || lk.Type != syscall.F_WRLCK {
		return 0
	}
	return int(lk.Pid)
}
func retire(ctx context.Context) error {
	f, err := os.OpenFile(socket()+".owner", os.O_RDWR, 0)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	pid := owner(f)
	if pid <= 1 {
		return nil
	}
	token := make([]byte, 32)
	if _, err = f.ReadAt(token, 0); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	proc := exec.CommandContext(ctx, "/bin/ps", "-ww", "-p", strconv.Itoa(pid), "-o", "command=")
	proc.Env = []string{"LC_ALL=C"}
	cmd, err := proc.Output()
	if err != nil || strings.TrimSpace(string(cmd)) != exe+" worker "+string(token) || owner(f) != pid {
		return errors.New("cannot verify managed worker")
	}
	if err = syscall.Kill(pid, syscall.SIGKILL); err != nil {
		return err
	}
	for owner(f) == pid {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(15 * time.Millisecond):
		}
	}
	return nil
}
func withLaunchLock(ctx context.Context, fn func() error) error {
	if err := privateDir(); err != nil {
		return err
	}
	f, err := os.OpenFile(socket()+".start", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return fn()
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}
func stopManaged() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return withLaunchLock(ctx, func() error { return retire(ctx) })
}
func ready(ctx context.Context) bool {
	return strings.HasPrefix(local(ctx, "health", nil, 250*time.Millisecond), "ready ")
}
func ensure(ctx context.Context) bool {
	if ready(ctx) {
		return true
	}
	if _, err := os.Lstat(socket() + ".json"); err != nil && os.Getenv("TYPESAFE_API_KEY") == "" {
		return false
	}
	err := withLaunchLock(ctx, func() error {
		if ready(ctx) {
			return nil
		}
		failed := socket() + ".failed"
		if st, err := os.Stat(failed); err == nil && time.Since(st.ModTime()) < 10*time.Second {
			return errors.New("startup cooldown")
		}
		cfg, err := readSettings()
		if err != nil {
			return err
		}
		// Recheck under the lock before replacing a stalled worker.
		if _, err := os.Stat(socket()); err == nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(75 * time.Millisecond):
			}
			if ready(ctx) {
				return nil
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		_ = os.WriteFile(failed, nil, 0600)
		if err := retire(ctx); err != nil {
			return err
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		var nonce [16]byte
		if _, err = rand.Read(nonce[:]); err != nil {
			return err
		}
		cmd := exec.Command(exe, "worker", hex.EncodeToString(nonce[:]))
		cmd.Dir = filepath.Dir(socket())
		cmd.Env = []string{"HOME=" + home(), "CONTEXT_SHIELD_SOCKET=" + socket()}
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		// Use a private pipe so the worker key is absent from argv, env and disk.
		data, err := json.Marshal(cfg)
		if err != nil {
			return err
		}
		cmd.Stdin = bytes.NewReader(data)
		if err = cmd.Start(); err != nil {
			return err
		}
		exit := make(chan struct{})
		go func() { cmd.Wait(); close(exit) }()
		for !ready(ctx) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-exit:
				return errors.New("worker exited")
			case <-time.After(25 * time.Millisecond):
			}
		}
		_ = os.Remove(failed)
		return nil
	})
	return err == nil
}
func checkLocal(client string, b []byte) Decision {
	ctx, cancel := context.WithTimeout(context.Background(), 8500*time.Millisecond)
	defer cancel()
	start, done := context.WithTimeout(ctx, 3*time.Second)
	ok := ensure(start)
	done()
	if !ok {
		return Decision{Verdict: Unavailable, Reason: "worker_unavailable"}
	}
	response := local(ctx, "check/"+client, b, 5*time.Second)
	if d := decodeDecision(response); d.Verdict != "" {
		return d
	}
	// Transport failure mid-request. Do not resubmit a potentially billed check.
	ensure(ctx)
	return Decision{Verdict: Unavailable, Reason: "worker_transport"}
}
func idleShutdown(server *http.Server, last *atomic.Int64, idle time.Duration, started time.Time) {
	for {
		remaining := idle - (time.Since(started) - time.Duration(last.Load()))
		if remaining <= 0 {
			server.Shutdown(context.Background())
			return
		}
		time.Sleep(remaining)
	}
}

func decodeDecision(response string) Decision {
	// Already-running workers from earlier releases return just the verdict.
	switch v := Verdict(response); v {
	case Pass, Replace, Unavailable:
		return Decision{Verdict: v, Reason: "legacy_worker"}
	}
	var d Decision
	if json.Unmarshal([]byte(response), &d) == nil && (d.Verdict == Pass || d.Verdict == Replace || d.Verdict == Unavailable) {
		return d
	}
	return Decision{}
}
