package camodisc_test

import (
	"context"
	"fmt"

	"github.com/uexeduck/camodisc"
)

// ExampleOpen shows the lifecycle of a Client. It is a compile-checked example
// without an Output comment, so it is not executed by go test; run against a
// real session with the live example in example_live_test.go.
func ExampleOpen() {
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

	user, err := client.WhoAmI(ctx)
	if err != nil {
		fmt.Println("whoami:", err)
		return
	}
	fmt.Println(user.Username)
}

// ExampleClient_Read shows a DOM read of a channel's most recent messages.
func ExampleClient_Read() {
	ctx := context.Background()
	client, err := camodisc.Open(ctx, camodisc.Options{SessionPath: "session.json"})
	if err != nil {
		fmt.Println("open:", err)
		return
	}
	defer client.Close()

	const channelURL = "https://discord.com/channels/<guild>/<channel>"
	msgs, err := client.Read(ctx, channelURL, 10)
	if err != nil {
		fmt.Println("read:", err)
		return
	}
	for _, msg := range msgs {
		fmt.Printf("%s: %s\n", msg.Author, msg.Content)
	}
}
