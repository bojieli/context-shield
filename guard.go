package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"
)

//go:embed policy.json
var defaults []byte

type Policy struct {
	Extra     map[string]map[string]string `json:"client_questions,omitempty"`
	Model     string                       `json:"model"`
	Threshold float64                      `json:"allow_below"`
	Questions map[string]string            `json:"questions"`
}

func (p Policy) forClient(name string) Policy {
	q := make(map[string]string)
	for k, v := range p.Questions {
		q[k] = v
	}
	for k, v := range p.Extra[name] {
		q[k] = v
	}
	p.Questions = q
	return p
}

type Verdict string

const (
	Pass        Verdict = "pass"
	Replace     Verdict = "replace"
	Unavailable Verdict = "unavailable"
	MaxBytes            = 32000
)

type Judge func(context.Context, []byte) Verdict

func jev(p Policy, key string, client *http.Client) Judge {
	questions := map[string]any{}
	for id, q := range p.Questions {
		questions[id] = map[string]string{"type": "noul", "instructions": q}
	}
	return func(ctx context.Context, data []byte) Verdict {
		body, err := json.Marshal(map[string]any{"model": p.Model, "questions": questions, "state": string(data)})
		if err != nil {
			return Unavailable
		}
		req, err := http.NewRequestWithContext(ctx, "POST", "https://api.typesafe.ai/v1/systemone", bytes.NewReader(body))
		if err != nil {
			return Unavailable
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := client.Do(req)
		if err != nil {
			return Unavailable
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return Unavailable
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		var out struct {
			Answers map[string]struct {
				Type string
				Noul *float64
			}
		}
		if err != nil || json.Unmarshal(raw, &out) != nil || len(out.Answers) != len(questions) {
			return Unavailable
		}
		v := Pass
		for id := range questions {
			a := out.Answers[id]
			if a.Type != "noul" || a.Noul == nil || *a.Noul < 0 || *a.Noul > 1 {
				return Unavailable
			}
			if *a.Noul >= p.Threshold {
				v = Replace
			}
		}
		return v
	}
}

type flight struct {
	done    chan struct{}
	result  Verdict
	expires time.Time
}
type Guard struct {
	mu         sync.Mutex
	entries    map[[32]byte]*flight
	slots      chan struct{}
	retryAfter time.Time
	judge      Judge
}

func newGuard(j Judge, n int) *Guard {
	return &Guard{entries: make(map[[32]byte]*flight), slots: make(chan struct{}, n), judge: j}
}

// Each process has a single immutable policy. Only digests and decisions survive requests.
func (g *Guard) check(ctx context.Context, data []byte) Verdict {
	if len(data) == 0 || len(data) > MaxBytes {
		return Unavailable
	}
	k := sha256.Sum256(data)
	g.mu.Lock()
	if f := g.entries[k]; f != nil && (f.expires.IsZero() || time.Now().Before(f.expires)) {
		g.mu.Unlock()
		select {
		case <-f.done:
			return f.result
		case <-ctx.Done():
			return Unavailable
		}
	}
	if time.Now().Before(g.retryAfter) {
		g.mu.Unlock()
		return Unavailable
	}
	if len(g.entries) >= 4096 {
		for key, v := range g.entries {
			if !v.expires.IsZero() {
				delete(g.entries, key)
				break
			}
		}
		if len(g.entries) >= 4096 {
			g.mu.Unlock()
			return Unavailable
		}
	}
	f := &flight{done: make(chan struct{}), result: Unavailable}
	g.entries[k] = f
	g.mu.Unlock()
	select {
	case g.slots <- struct{}{}:
		g.mu.Lock()
		paused := time.Now().Before(g.retryAfter)
		g.mu.Unlock()
		if !paused && ctx.Err() == nil {
			f.result = g.judge(ctx, data)
			if f.result == Unavailable {
				g.mu.Lock()
				g.retryAfter = time.Now().Add(10 * time.Second)
				g.mu.Unlock()
			}
		}
		<-g.slots
	case <-ctx.Done():
	}
	g.mu.Lock()
	if f.result == Unavailable {
		delete(g.entries, k)
	} else {
		f.expires = time.Now().Add(5 * time.Minute)
	}
	close(f.done)
	g.mu.Unlock()
	return f.result
}

var invalid = errors.New("invalid policy or missing TYPESAFE_API_KEY")
