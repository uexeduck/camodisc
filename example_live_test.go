//go:build live

package camodisc_test

import (
	"context"
	"fmt"
	"os"

	"github.com/uexeduck/camodisc"
)

// ExampleClient_Send is a live example gated by the "live" build tag. Set
// CAMODISC_LIVE_CHANNEL_URL and run with:
//
//	go test -tags live -run ExampleClient_Send ./...
//
// It has no Output comment so it is compiled but not executed automatically.
func ExampleClient_Send() {
	channelURL := os.Getenv("CAMODISC_LIVE_CHANNEL_URL")
	if channelURL == "" {
		return
	}
	ctx := context.Background()
	client, err := camodisc.Open(ctx, camodisc.Options{
		SessionPath: "session.json",
		CredsPath:   "creds.txt",
	})
	if err != nil {
		fmt.Println("open:", err)
		return
	}
	defer client.Close()

	msg, err := client.Send(ctx, channelURL, "hello from camodisc")
	if err != nil {
		fmt.Println("send:", err)
		return
	}
	fmt.Println(msg.ID)
}
