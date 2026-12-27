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
