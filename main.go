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
	"syscall"
	"time"
)

func home() string { h, _ := os.UserHomeDir(); return h }
func socket() string {
	if s := os.Getenv("SIEVE_SOCKET"); s != "" {
		return s
	}
	return filepath.Join(home(), ".context-sieve", "guard.sock")
}
func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	path := fs.String("policy", "", "JSON policy file")
	parallel := fs.Int("parallel", 16, "max simultaneous Jev requests")
	demo := fs.Bool("demo", false, "offline test only, blocks SIEVE_TEST_BLOCK")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *parallel < 1 || *parallel > 256 || fs.NArg() != 0 {
		return errors.New("invalid arguments")
	}
	data := defaults
	if *path != "" {
		var err error
		data, err = os.ReadFile(*path)
		if err != nil {
			return err
		}
	}
	var p Policy
	key := strings.TrimSpace(os.Getenv("TYPESAFE_API_KEY"))
	if json.Unmarshal(data, &p) != nil || p.Threshold <= 0 || p.Threshold > 1 || len(p.Questions) == 0 || p.Model == "" || (!*demo && key == "") {
		return invalid
	}
	for id, q := range p.Questions {
		if id == "" || strings.TrimSpace(q) == "" {
			return invalid
		}
	}
	client := &http.Client{Timeout: 3500 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	judge := jev(p, key, client)
	if *demo {
		log.Print("DEMO only: no real moderation")
		judge = func(_ context.Context, b []byte) Verdict {
			if bytes.Contains(b, []byte("SIEVE_TEST_BLOCK")) {
				return Replace
			}
			return Pass
		}
	}
	g := newGuard(judge, *parallel)
	s := socket()
	dir := filepath.Dir(s)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 || int(st.Sys().(*syscall.Stat_t).Uid) != os.Getuid() {
		return errors.New("socket directory must be private and owned by current user")
	}
	lock, err := os.OpenFile(s+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return errors.New("guard already running")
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
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			fmt.Fprintf(w, "ready demo=%t", *demo)
			return
		}
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBytes))
		if err != nil || r.Method != "POST" || r.URL.Path != "/check" {
			http.Error(w, "invalid", 400)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
		defer cancel()
		fmt.Fprint(w, g.check(ctx, b))
	})
	log.Print("listening on ", s)
	return (&http.Server{Handler: handler, ReadTimeout: time.Second * 3, WriteTimeout: time.Second * 6, IdleTimeout: time.Second * 5}).Serve(ln)
}
func local(route string, b []byte) string {
	c := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket())
	}}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Post("http://localhost/"+route, "application/json", bytes.NewReader(b))
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, 128))
	if err != nil || resp.StatusCode != 200 {
		return ""
	}
	return string(out)
}
func run(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "serve":
			return serve(args[1:])
		case "status":
			if s := local("health", nil); s != "" {
				fmt.Println(s)
				return nil
			}
			return errors.New("guard unavailable")
		case "hook", "install", "uninstall", "delegate":
			if len(args) == 2 && (args[1] == "claude" || args[1] == "codex") {
				if args[0] == "delegate" {
					fmt.Println(delegate(args[1], os.Stdin, func(b []byte) Verdict { return Verdict(local("check", b)) }))
					return nil
				}
				if args[0] != "hook" {
					return configure(args[1], args[0] == "install")
				}
				var e Event
				if err := json.NewDecoder(os.Stdin).Decode(&e); err != nil {
					return errors.New("invalid hook event")
				}
				result := adapt(args[1], e, func(b []byte) Verdict { return Verdict(local("check", b)) })
				if result != nil {
					return json.NewEncoder(os.Stdout).Encode(result)
				}
				return nil
			}
		}
	}
	return errors.New("usage: context-sieve serve [-demo] [-parallel 16] [-policy file] | status | (install|uninstall|hook|delegate) (codex|claude)")
}
func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
