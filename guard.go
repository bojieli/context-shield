package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"
)

//go:embed policy.json
var defaults []byte

type Policy struct {
	Thresholds map[string]float64           `json:"thresholds,omitempty"`
	Extra      map[string]map[string]string `json:"client_questions,omitempty"`
	Model      string                       `json:"model"`
	Threshold  float64                      `json:"allow_below"`
	Questions  map[string]string            `json:"questions"`
}

func (p Policy) forClient(name string) Policy {
	q := make(map[string]string)
	for k, v := range p.Questions {
		q[k] = v
	}
	for k, v := range p.Extra[name] {
		q[k] = v
	}
	p.Thresholds = maps.Clone(p.Thresholds)
	for id := range p.Thresholds {
		if _, ok := q[id]; !ok {
			delete(p.Thresholds, id)
		}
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

// Decision holds only policy metadata and numeric results. Reason is a fixed
// diagnostic code, never a response body, error message or input fragment.
type Decision struct {
	Thresholds map[string]float64 `json:"thresholds,omitempty"`
	Verdict    Verdict            `json:"verdict"`
	Scores     map[string]float64 `json:"scores,omitempty"`
	Triggered  []string           `json:"triggered_rules,omitempty"`
	Model      string             `json:"model,omitempty"`
	Threshold  float64            `json:"threshold,omitempty"`
	Cached     bool               `json:"cached"`
	Reason     string             `json:"reason,omitempty"`
}

func (d Decision) clone() Decision {
	d.Thresholds = maps.Clone(d.Thresholds)
	d.Scores = maps.Clone(d.Scores)
	d.Triggered = slices.Clone(d.Triggered)
	return d
}

type Judge func(context.Context, []byte) Verdict

func jev(p Policy, key string, client *http.Client) Judge {
	detailed := jevDetailed(p, key, client)
	return func(ctx context.Context, data []byte) Verdict { return detailed(ctx, data).Verdict }
}

func jevDetailed(p Policy, key string, client *http.Client) func(context.Context, []byte) Decision {
	failure := func(reason string) Decision {
		return Decision{Verdict: Unavailable, Model: p.Model, Threshold: p.Threshold, Thresholds: p.Thresholds, Reason: reason}
	}
	questions := map[string]any{}
	for id, q := range p.Questions {
		questions[id] = map[string]string{"type": "noul", "instructions": q}
	}
	return func(ctx context.Context, data []byte) Decision {
		body, err := json.Marshal(map[string]any{"model": p.Model, "questions": questions, "state": string(data)})
		if err != nil {
			return failure("encode_request")
		}
		req, err := http.NewRequestWithContext(ctx, "POST", "https://api.typesafe.ai/v1/systemone", bytes.NewReader(body))
		if err != nil {
			return failure("create_request")
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := client.Do(req)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return failure("timeout")
			}
			if errors.Is(err, context.Canceled) {
				return failure("canceled")
			}
			return failure("connection")
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return failure("http_" + strconv.Itoa(resp.StatusCode))
		}
		const maxResponse = 1 << 20
		raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
		if errors.Is(err, context.DeadlineExceeded) {
			return failure("timeout")
		}
		var out struct {
			Answers map[string]struct {
				Type string
				Noul *float64
			}
		}
		if err != nil || len(raw) > maxResponse || json.Unmarshal(raw, &out) != nil || len(out.Answers) != len(questions) {
			return failure("invalid_response")
		}
		d := Decision{Verdict: Pass, Model: p.Model, Threshold: p.Threshold, Thresholds: p.Thresholds, Scores: make(map[string]float64, len(questions))}
		for id := range questions {
			a := out.Answers[id]
			if a.Type != "noul" || a.Noul == nil || *a.Noul < 0 || *a.Noul > 1 {
				return failure("invalid_response")
			}
			d.Scores[id] = *a.Noul
			cutoff, ok := p.Thresholds[id]
			if !ok {
				cutoff = p.Threshold
			}
			if *a.Noul >= cutoff {
				d.Triggered = append(d.Triggered, id)
				d.Verdict = Replace
			}
		}
		slices.Sort(d.Triggered)
		return d
	}
}

type flight struct {
	done    chan struct{}
	result  Decision
	expires time.Time
}
type Guard struct {
	mu         sync.Mutex
	entries    map[[32]byte]*flight
	slots      chan struct{}
	retryAfter time.Time
	judge      func(context.Context, []byte) Decision
}

func newGuard(j Judge, n int) *Guard {
	return newDetailedGuard(func(ctx context.Context, data []byte) Decision {
		return Decision{Verdict: j(ctx, data)}
	}, n)
}

func newDetailedGuard(j func(context.Context, []byte) Decision, n int) *Guard {
	return &Guard{entries: make(map[[32]byte]*flight), slots: make(chan struct{}, n), judge: j}
}

func (g *Guard) check(ctx context.Context, data []byte) Verdict {
	return g.checkDetailed(ctx, data).Verdict
}

// Each guard has a single immutable policy. Only digests and decisions survive requests.
func (g *Guard) checkDetailed(ctx context.Context, data []byte) Decision {
	if len(data) == 0 {
		return Decision{Verdict: Unavailable, Reason: "empty"}
	}
	if len(data) > MaxBytes {
		return Decision{Verdict: Unavailable, Reason: "oversize"}
	}
	k := sha256.Sum256(data)
	g.mu.Lock()
	if f := g.entries[k]; f != nil && (f.expires.IsZero() || time.Now().Before(f.expires)) {
		g.mu.Unlock()
		select {
		case <-f.done:
			d := f.result.clone()
			d.Cached = d.Verdict != Unavailable
			return d
		case <-ctx.Done():
			return Decision{Verdict: Unavailable, Reason: "wait_timeout"}
		}
	}
	if time.Now().Before(g.retryAfter) {
		g.mu.Unlock()
		return Decision{Verdict: Unavailable, Reason: "cooldown"}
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
			return Decision{Verdict: Unavailable, Reason: "capacity"}
		}
	}
	f := &flight{done: make(chan struct{}), result: Decision{Verdict: Unavailable, Reason: "queue_timeout"}}
	g.entries[k] = f
	g.mu.Unlock()
	select {
	case g.slots <- struct{}{}:
		g.mu.Lock()
		paused := time.Now().Before(g.retryAfter)
		g.mu.Unlock()
		if paused {
			f.result.Reason = "cooldown"
		} else if ctx.Err() == nil {
			f.result = g.judge(ctx, data)
			if f.result.Verdict == Unavailable {
				g.mu.Lock()
				g.retryAfter = time.Now().Add(10 * time.Second)
				g.mu.Unlock()
			}
		}
		<-g.slots
	case <-ctx.Done():
	}
	g.mu.Lock()
	if f.result.Verdict == Unavailable {
		delete(g.entries, k)
	} else {
		f.expires = time.Now().Add(5 * time.Minute)
	}
	close(f.done)
	g.mu.Unlock()
	return f.result.clone()
}

var invalid = errors.New("invalid policy or missing TYPESAFE_API_KEY")
