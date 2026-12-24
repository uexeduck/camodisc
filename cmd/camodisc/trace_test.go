package main

import (
	"net/http"
	"strings"
	"testing"
)

func TestTraceFlagParsing(t *testing.T) {
	o, err := parseArgs([]string{"-trace"})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if !o.trace {
		t.Fatalf("trace flag not parsed: %+v", o)
	}
	o, err = parseArgs(nil)
	if err != nil || o.trace {
		t.Fatalf("default trace = %v (err %v), want false", o.trace, err)
	}
}

func TestTraceDaemonModePrintsPhases(t *testing.T) {
	stub, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
		"/whoami": func(w http.ResponseWriter, r *http.Request, _ []byte) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"1","username":"me"}`))
		},
		"/debug/network": jsonReply(`{"enabled":true,"totals":{"started":2,"responses":2,"failed":0,"static":0,"webSocketFramesSent":0,"webSocketFramesReceived":0},"endpoints":[],"failures":[],"posts":[],"phases":[{"name":"read","startedAt":"2026-12-24T00:00:00Z","elapsedMs":12.5,"reqAtStart":0,"respAtStart":0,"failAtStart":0,"postsAtStart":0,"requests":2,"responses":2,"failures":0,"posts":0}],"webSocket":{"connections":0,"framesSent":0,"framesReceived":0},"generatedAt":"2026-12-24T00:00:01Z"}`),
	})
	code, out, errOut := runCLI(t, "-trace", "--whoami", "--state", state)
	if code != 0 {
		t.Fatalf("code=%d err=%q out=%q", code, errOut, out)
	}
	if !strings.Contains(out, "me") {
		t.Fatalf("whoami output missing: %q", out)
	}
	for _, want := range []string{
		"== telemetry ==",
		"phase read elapsedMs=12.5 req=2 resp=2 fail=0 posts=0",
	} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr missing %q\nstderr:\n%s", want, errOut)
		}
	}
	reqs := stub.find("/debug/network")
	if len(reqs) != 1 {
		t.Fatalf("/debug/network calls = %d, want 1", len(reqs))
	}
	if reqs[0].Method != http.MethodGet || reqs[0].Auth != "Bearer tok" {
		t.Fatalf("request = %+v, want authenticated GET", reqs[0])
	}
}

func TestTraceDaemonModeDisabledShape(t *testing.T) {
	_, state := newStubDaemon(t, map[string]func(http.ResponseWriter, *http.Request, []byte){
		"/whoami": func(w http.ResponseWriter, r *http.Request, _ []byte) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"1","username":"me"}`))
		},
		"/debug/network": jsonReply(`{"enabled":false}`),
	})
	code, _, errOut := runCLI(t, "-trace", "--whoami", "--state", state)
	if code != 0 {
		t.Fatalf("code=%d err=%q", code, errOut)
	}
	if !strings.Contains(errOut, "== telemetry ==") || !strings.Contains(errOut, "enabled=false") {
		t.Fatalf("stderr missing disabled telemetry: %q", errOut)
	}
}
