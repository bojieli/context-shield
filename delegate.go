package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"
)

// Drain excess bytes without forwarding any partial result.
type bounded struct{ data []byte }

func (b *bounded) Write(p []byte) (int, error) {
	n := min(len(p), MaxBytes+1-len(b.data))
	b.data = append(b.data, p[:n]...)
	return len(p), nil
}
func delegate(client string, input io.Reader, check func([]byte) Verdict) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	args := []string{"exec", "--ephemeral", "--sandbox", "read-only", "-"}
	if client == "claude" {
		args = []string{"-p", "--output-format", "text", "--no-session-persistence", "--tools", ""}
	}
	cmd := exec.CommandContext(ctx, client, args...)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "TYPESAFE_API_KEY=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	var out bounded
	cmd.Stdin = input
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	if cmd.Run() != nil || len(out.data) > MaxBytes || len(out.data) == 0 || !utf8.Valid(out.data) {
		return unavailable
	}
	switch check(out.data) {
	case Pass:
		return string(out.data)
	case Replace:
		return filtered
	default:
		return unavailable
	}
}
