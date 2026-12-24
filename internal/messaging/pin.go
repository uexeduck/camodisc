package messaging

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/mxschmitt/playwright-go"

	"github.com/uexeduck/camodisc/internal/discord"
)

// PinMessage pins messageID in channelID via PUT /channels/{id}/pins/{mid}.
func PinMessage(ctx context.Context, page playwright.Page, channelID, messageID string) error {
	channelID, err := validateSnowflake(channelID, "channelID")
	if err != nil {
		return err
	}
	msgID, err := validateSnowflake(messageID, "messageID")
	if err != nil {
		return err
	}
	ok, _, info := apiRequest(
		ctx, page, "PUT",
		fmt.Sprintf("/channels/%s/pins/%s", channelID, msgID),
		nil,
	)
	if !ok {
		return fmt.Errorf("pin %s failed: %s", msgID, info)
	}
	return nil
}

// UnpinMessage unpins messageID in channelID via
// DELETE /channels/{id}/pins/{mid}.
func UnpinMessage(ctx context.Context, page playwright.Page, channelID, messageID string) error {
	channelID, err := validateSnowflake(channelID, "channelID")
	if err != nil {
		return err
	}
	msgID, err := validateSnowflake(messageID, "messageID")
	if err != nil {
		return err
	}
	ok, _, info := apiRequest(
		ctx, page, "DELETE",
		fmt.Sprintf("/channels/%s/pins/%s", channelID, msgID),
		nil,
	)
	if !ok {
		return fmt.Errorf("unpin %s failed: %s", msgID, info)
	}
	return nil
}

// ListPins returns the pinned messages in channelID flattened to Message.
func ListPins(ctx context.Context, page playwright.Page, channelID string) ([]discord.Message, error) {
	channelID, err := validateSnowflake(channelID, "channelID")
	if err != nil {
		return nil, err
	}
	ok, data, info := apiRequest(
		ctx, page, "GET",
		fmt.Sprintf("/channels/%s/pins", channelID),
		nil,
	)
	if !ok {
		return nil, fmt.Errorf("list pins failed: %s", info)
	}
	pins := make([]discord.Message, 0)
	if len(bytes.TrimSpace(data)) == 0 {
		return pins, nil
	}
	var raw []discord.APIMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("decode pins: %w", err)
	}
	for i := range raw {
		pins = append(pins, discord.FlattenAPIMessage(raw[i]))
	}
	return pins, nil
}
