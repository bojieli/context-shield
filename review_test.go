package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestDetailedScoresSurviveCache(t *testing.T) {
	p := Policy{Model: "test", Threshold: .5, Questions: map[string]string{"b": "second", "a": "first", "c": "third"}}
	calls := 0
	c := &http.Client{Transport: rt(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"answers":{"b":{"type":"noul","noul":0.5},"c":{"type":"noul","noul":0.17},"a":{"type":"noul","noul":0.99}}}`))}, nil
	})}
	g := newDetailedGuard(jevDetailed(p, "fixture", c), 1)
	check := func() Decision { return g.checkDetailed(context.Background(), []byte("fixture")) }
	d := check()
	if d.Verdict != Replace || d.Cached || strings.Join(d.Triggered, ",") != "a,b" || d.Scores["c"] != .17 {
		t.Fatal(d)
	}
	d.Scores["c"] = 1
	d.Triggered[0] = "changed"
	got := check()
	if !got.Cached || got.Scores["c"] != .17 || got.Triggered[0] != "a" || calls != 1 {
		t.Fatal(got)
	}
}

func TestOldWorkerDecisions(t *testing.T) {
	for _, v := range []Verdict{Pass, Replace, Unavailable} {
		d := decodeDecision(string(v))
		if d.Verdict != v || d.Reason != "legacy_worker" || len(d.Scores) != 0 {
			t.Fatal(d)
		}
	}
	if d := decodeDecision("untrusted value"); d.Verdict != "" {
		t.Fatal(d)
	}
}

func TestSeparateThresholds(t *testing.T) {
	cfg := settings{Demo: true, Policy: defaults, Parallel: 1}
	p, err := cfg.validate()
	if err != nil {
		t.Fatal(err)
	}
	if p.Threshold != 0.7 || len(p.Thresholds) != 0 {
		t.Fatal("expected a uniform default cutoff of 0.7")
	}
	// Exercise custom overrides independently of the bundled defaults.
	p.Threshold = 0.5
	p.Thresholds = map[string]float64{"computer_security": 0.7}
	for _, tc := range []struct {
		security, abuse string
		want            Verdict
		rule            string
	}{
		{"0.56", "0.05", Pass, ""},
		{"0.69", "0.5", Replace, "abuse"},
		{"0.7", "0.04", Replace, "computer_security"},
		{"0.76", "0.04", Replace, "computer_security"},
	} {
		body := `{"answers":{"computer_security":{"type":"noul","noul":` + tc.security + `},"abuse":{"type":"noul","noul":` + tc.abuse + `},"biosecurity":{"type":"noul","noul":0.03},"model_misuse":{"type":"noul","noul":0.17}}}`
		c := &http.Client{Transport: rt(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		d := jevDetailed(p.forClient("codex"), "test", c)(context.Background(), []byte("fixture"))
		if d.Verdict != tc.want || strings.Join(d.Triggered, ",") != tc.rule || d.Thresholds["computer_security"] != 0.7 || d.Threshold != 0.5 {
			t.Fatal(d)
		}
	}
	for _, bad := range []string{`"unknown":0.7`, `"computer_security":1.1`, `"computer_security":0`} {
		cfg.Policy = []byte(`{"model":"test","questions":{"computer_security":"q"},"allow_below":0.5,"thresholds":{` + bad + `}}`)
		if _, err := cfg.validate(); err == nil {
			t.Fatal("unexpected acceptance", bad)
		}
	}
}

func TestAllProfileThresholds(t *testing.T) {
	p, err := (settings{Demo: true, Policy: defaults, Parallel: 1}).validate()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"codex", "claude"} {
		profile := p.forClient(name)
		if profile.Questions["biosecurity"] == "" {
			t.Fatal(name, "missing biosecurity rule")
		}
		for rule := range profile.Questions {
			for _, tc := range []struct {
				score float64
				want  Verdict
			}{{0.69, Pass}, {0.7, Replace}} {
				c := &http.Client{Transport: rt(func(r *http.Request) (*http.Response, error) {
					var body struct{ Questions map[string]any }
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Fatal(err)
					}
					answers := map[string]any{}
					for k := range body.Questions {
						score := 0.01
						if k == rule {
							score = tc.score
						}
						answers[k] = Obj{"type": "noul", "noul": score}
					}
					raw, err := json.Marshal(Obj{"answers": answers})
					if err != nil {
						t.Fatal(err)
					}
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
				})}
				d := jevDetailed(profile, "fixture", c)(context.Background(), []byte("synthetic"))
				if d.Verdict != tc.want || d.Scores[rule] != tc.score || (tc.want == Replace && strings.Join(d.Triggered, ",") != rule) {
					t.Fatal(name, rule, d)
				}
			}
		}
	}
}
