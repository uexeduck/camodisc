// Command send-hi lists the channels in a server and sends a "hi" message.
//
// Run from the repo root:
//
//	go run ./examples/send-hi
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	camodisc "github.com/uexeduck/camodisc"
)

func main() {
	ctx := context.Background()

	// Zero config: binary and session are found at their default locations
	// (see `camodisc -setup`). A visible browser window opens by default.
	client, err := camodisc.Open(ctx, camodisc.Options{})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	const guildID = "1111111111111111111" // example-guild
	const channelURL = "https://discord.com/channels/1111111111111111111/2222222222222222222"

	channels, err := client.Channels(ctx, guildID)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	for _, ch := range channels {
		fmt.Printf("%s  #%s (type %d)\n", ch.ID, ch.Name, ch.Type)
	}

	msg, err := client.Send(ctx, channelURL, "hi")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	fmt.Printf("sent %s as %s\n", msg.ID, msg.Author)
}
