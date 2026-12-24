package main

import (
	"context"
	"fmt"
	"io"

	"github.com/uexeduck/camodisc/internal/telemetry"
)

// traceCollector returns a new collector when --trace is active, else nil.
func traceCollector(o *options) *telemetry.Collector {
	if o == nil || !o.trace {
		return nil
	}
	return telemetry.New()
}

// tracePhaseName derives the endpoint-style operation name for direct-mode
// phases from the parsed CLI flags.
func tracePhaseName(o *options) string {
	if o == nil {
		return "op"
	}
	switch {
	case o.read != "" || o.url != "":
		return "read"
	case o.whoami:
		return "whoami"
	case o.send != "":
		return "send"
	case o.purge != "":
		return "purge"
	case len(o.deleteIDs) > 0:
		return "delete"
	case o.react != "":
		return "react"
	case o.unreact != "":
		return "unreact"
	case o.edit != "":
		return "edit"
	case o.reply != "":
		return "reply"
	case o.slash != "":
		return "slash"
	case o.typing != "":
		return "typing"
	case o.watch != "":
		return "watch"
	case o.export != "":
		return "export"
	case o.login:
		return "login"
	}
	return "op"
}

// printTelemetry writes the compact phase summary used by --trace.
func printTelemetry(w io.Writer, sum telemetry.Summary) {
	fmt.Fprintln(w, "== telemetry ==")
	if !sum.Enabled {
		fmt.Fprintln(w, "enabled=false")
		return
	}
	for _, p := range sum.Phases {
		fmt.Fprintf(w, "phase %s elapsedMs=%.1f req=%d resp=%d fail=%d posts=%d\n",
			p.Name, p.ElapsedMs, p.Requests, p.Responses, p.Failures, p.Posts)
	}
	t := sum.Totals
	fmt.Fprintf(w, "totals req=%d resp=%d fail=%d static=%d wsSent=%d wsRecv=%d\n",
		t.Started, t.Responses, t.Failed, t.Static, t.WebSocketFramesSent, t.WebSocketFramesReceived)
	for _, post := range sum.Posts {
		fmt.Fprintf(w, "post %s %s%s phase=%s bytes=%d\n",
			post.Method, post.Host, post.Path, post.Phase, post.Bytes)
	}
}

func (a *app) printDaemonTelemetry(ctx context.Context) error {
	sum, err := a.daemon.Network(ctx)
	if err != nil {
		return err
	}
	printTelemetry(a.errOut, sum)
	return nil
}
