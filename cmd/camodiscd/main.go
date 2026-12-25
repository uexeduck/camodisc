// Command camodiscd runs the long-lived camodisc HTTP daemon.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/uexeduck/camodisc/internal/browser"
	"github.com/uexeduck/camodisc/internal/daemon"
)

func main() {
	os.Exit(run())
}

func run() int {
	statePath := flag.String("state", "camodiscd.json", "path to the daemon state file (port, pid, token)")
	credsPath := flag.String("creds", "creds.txt", "path to creds.txt")
	sessionPath := flag.String("session", "", "path to session.json (default resolved from CAMODISC_SESSION_PATH, ./session.json, or XDG data dir)")
	headless := flag.Bool("headless", false, "hide the browser window")
	headed := flag.Bool("headed", false, "show the browser window (the default)")
	humanize := flag.Bool("humanize", false, "human-like mouse and typing")
	loginOnStart := flag.Bool("login-on-start", false, "open the browser session before serving (automatic when the default session exists)")
	allowWriteTools := flag.Bool("allow-write-tools", false, "allow write-scope tools without the X-Camodisc-Allow-Write header")
	auditLogPath := flag.String("audit-log", "", "path to the send audit JSONL log (default camodisc-audit.jsonl)")
	traceNetwork := flag.Bool("trace-network", false, "collect network/timing telemetry and serve GET /debug/network")
	domMode := flag.Bool("dom-mode", false, "route message mutations through the Discord web UI instead of direct REST calls")
	noPprof := flag.Bool("no-pprof", false, "disable /debug/pprof/heap and /debug/pprof/profile endpoints")
	flag.Parse()

	loginOnStartSet := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "login-on-start" {
			loginOnStartSet = true
		}
	})

	if *headless && *headed {
		fmt.Fprintln(os.Stderr, "camodiscd: --headless and --headed are mutually exclusive")
		return 2
	}

	srv, err := daemon.New(daemon.Options{
		CredsPath:       *credsPath,
		SessionPath:     *sessionPath,
		Headless:        *headless && !*headed,
		Humanize:        *humanize,
		AllowWriteTools: *allowWriteTools,
		DisablePprof:    *noPprof,
		AuditLogPath:    *auditLogPath,
		TraceNetwork:    *traceNetwork,
		DomMode:         *domMode,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "camodiscd: %v\n", err)
		return 1
	}
	shouldLogin := *loginOnStart
	if !loginOnStartSet && browser.SessionExists(browser.DefaultSessionPath()) {
		shouldLogin = true
	}
	if shouldLogin {
		fmt.Fprintln(os.Stderr, "camodiscd: opening browser session...")
		if err := srv.EnsureLogin(); err != nil {
			if !loginOnStartSet && browser.IsLoginRequired(err) {
				fmt.Fprintf(os.Stderr, "camodiscd: default session not usable (%v); serving anyway (run camodisc setup)\n", err)
			} else {
				fmt.Fprintf(os.Stderr, "camodiscd: login failed: %v\n", err)
				srv.Close()
				return 1
			}
		}
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintf(os.Stderr, "camodiscd: listen: %v\n", err)
		srv.Close()
		return 1
	}
	port := ln.Addr().(*net.TCPAddr).Port
	state := daemon.State{Port: port, PID: os.Getpid(), Token: srv.Token()}
	if err := daemon.WriteState(*statePath, state); err != nil {
		fmt.Fprintf(os.Stderr, "camodiscd: write state: %v\n", err)
		_ = ln.Close()
		srv.Close()
		return 1
	}

	httpSrv := &http.Server{Handler: srv.Handler()}
	errCh := make(chan error, 1)
	go func() {
		errCh <- httpSrv.Serve(ln)
	}()

	fmt.Printf("camodiscd ready on http://127.0.0.1:%d (pid %d, state %s)\n", port, os.Getpid(), *statePath)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	exitCode := 0
	select {
	case <-ctx.Done():
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(os.Stderr, "camodiscd: serve: %v\n", err)
			exitCode = 1
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		// An in-flight /watch stream holds the handler open; force it closed
		// so the watcher context cancels and the session mutex is released.
		_ = httpSrv.Close()
	}
	srv.Close()
	daemon.RemoveState(*statePath)
	return exitCode
}
