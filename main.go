package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

func home() string { h, _ := os.UserHomeDir(); return h }
func socket() string {
	if s := os.Getenv("CONTEXT_SHIELD_SOCKET"); s != "" {
		return s
	}
	return filepath.Join(home(), ".context-shield", "guard.sock")
}
func serve(cfg settings, token string) error {
	p, err := cfg.validate()
	if err != nil {
		return err
	}
	if err = privateDir(); err != nil {
		return err
	}
	client := &http.Client{Timeout: 3500 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	guards := map[string]*Guard{}
	slots := make(chan struct{}, cfg.Parallel)
	if cfg.Demo {
		log.Print("DEMO only: no real moderation")
	}
	for _, name := range []string{"codex", "claude"} {
		judge := jevDetailed(p.forClient(name), cfg.Key, client)
		if cfg.Demo {
			judge = func(_ context.Context, b []byte) Decision {
				d := Decision{Model: "demo", Threshold: p.Threshold, Verdict: Pass, Scores: map[string]float64{"demo_marker": 0}}
				if bytes.Contains(b, []byte("CONTEXT_SHIELD_TEST_BLOCK")) || (name == "claude" && bytes.Contains(b, []byte("CONTEXT_SHIELD_TEST_FRONTIER"))) {
					d.Scores["demo_marker"] = 1
					d.Triggered = []string{"demo_marker"}
					d.Verdict = Replace
				}
				return d
			}
		}
		g := newDetailedGuard(judge, cfg.Parallel)
		g.slots = slots
		guards[name] = g
	}
	s := socket()
	lock, err := os.OpenFile(s+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return errors.New("guard already running")
	}
	if token != "" {
		f, err := claim(token)
		if err != nil {
			return err
		}
		defer f.Close()
	}
	if info, err := os.Lstat(s); err == nil && info.Mode()&os.ModeSocket != 0 {
		if err = os.Remove(s); err != nil {
			return err
		}
	}
	ln, err := net.Listen("unix", s)
	if err != nil {
		return err
	}
	defer ln.Close()
	started := time.Now()
	var last atomic.Int64
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			fmt.Fprintf(w, "ready demo=%t", cfg.Demo)
			return
		}
		last.Store(int64(time.Since(started)))
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBytes))
		g := guards[strings.TrimPrefix(r.URL.Path, "/check/")]
		if err != nil || r.Method != "POST" || g == nil {
			http.Error(w, "invalid", 400)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
		defer cancel()
		decision := g.checkDetailed(ctx, b)
		if r.Header.Get("Accept") == "application/json" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(decision)
			return
		}
		fmt.Fprint(w, decision.Verdict)
	})
	log.Print("listening on ", s)
	server := &http.Server{Handler: handler, ReadTimeout: time.Second * 3, WriteTimeout: time.Second * 6, IdleTimeout: time.Second * 5}
	if cfg.Idle > 0 {
		go idleShutdown(server, &last, cfg.Idle, started)
	}
	return server.Serve(ln)
}
func local(ctx context.Context, route string, b []byte, timeout time.Duration) string {
	c := http.Client{Timeout: timeout, Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket())
	}}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, "POST", "http://localhost/"+route, bytes.NewReader(b))
	if err != nil {
		return ""
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || resp.StatusCode != 200 {
		return ""
	}
	return string(out)
}

const help = `Context Shield screens tool output and subagent replies with Jev.

  context-shield install codex       Add user hooks, then review them in /hooks
  context-shield install claude      Add user hooks, then restart Claude Code
  context-shield uninstall CLIENT    Remove only Context Shield hooks
  context-shield logs               Review decisions (--blocked --last 20 --follow --json --content)
  context-shield status              Check the local worker without starting it
  context-shield stop                Stop the managed worker until the next check
  context-shield delegate CLIENT     Run a child task using a prompt from stdin
  context-shield serve --help        Show foreground server options
  context-shield init --help         Show optional saved settings (includes key)

CLIENT is codex or claude. Export TYPESAFE_API_KEY before launching the CLI.
Covered output goes to TypeSafe. If screening fails, the original passes through.`

func run(args []string) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		fmt.Println(help)
		return nil
	}
	if len(args) > 0 {
		switch args[0] {
		case "logs":
			return logs(args[1:])
		case "serve":
			cfg, err := options("serve", args[1:])
			if err != nil {
				return err
			}
			return serve(cfg, "")
		case "init":
			return configureLazy(args[1:])
		case "stop":
			return stopManaged()
		case "worker":
			if len(args) != 2 || len(args[1]) != 32 {
				return invalid
			}
			var cfg settings
			if err := json.NewDecoder(os.Stdin).Decode(&cfg); err != nil {
				return invalid
			}
			return serve(cfg, args[1])
		case "status":
			if s := local(context.Background(), "health", nil, 500*time.Millisecond); s != "" {
				fmt.Println(s)
				return nil
			}
			return errors.New("guard unavailable")
		case "hook", "install", "uninstall", "delegate":
			if len(args) == 2 && (args[1] == "claude" || args[1] == "codex") {

				if args[0] == "delegate" {
					fmt.Println(delegate(args[1], os.Stdin, auditor(args[1], Event{Event: "Delegate", Name: "delegate"})))
					return nil
				}
				if args[0] != "hook" {
					if err := configure(args[1], args[0] == "install"); err != nil {
						return err
					}
					if args[0] == "install" {
						fmt.Println("Restart", args[1], "and review Context Shield in /hooks.")
						if args[1] == "codex" {
							fmt.Println("Trust both hook definitions before use.")
						}
					}
					return nil
				}
				var e Event
				if err := json.NewDecoder(os.Stdin).Decode(&e); err != nil {
					return errors.New("invalid hook event")
				}
				result := adaptAudited(args[1], e)
				if result != nil {
					return json.NewEncoder(os.Stdout).Encode(result)
				}
				return nil
			}
		}
	}
	return errors.New("usage: context-shield (init|serve) [-demo] [-parallel 16] [-policy file] | logs [options] | status | stop | (install|uninstall|hook|delegate) (codex|claude)")
}
func main() {
	if err := run(os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
