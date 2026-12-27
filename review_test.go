package main

import (
	"context"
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
	if p.Threshold != 0.5 || len(p.Thresholds) != 0 {
		t.Fatal("expected a uniform default cutoff of 0.5")
	}
	// Exercise custom overrides independently of the bundled defaults.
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
		body := `{"answers":{"computer_security":{"type":"noul","noul":` + tc.security + `},"abuse":{"type":"noul","noul":` + tc.abuse + `},"model_misuse":{"type":"noul","noul":0.17}}}`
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
