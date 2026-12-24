package slash

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/reading"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/mxschmitt/playwright-go"
)

type rawAPIMessage struct {
	discord.APIMessage
	Interaction map[string]any `json:"interaction"`
}

// apiClient returns a Discord REST client for the page's session token, or nil
// when no token is available within waitTokenS seconds (zero reads it once
// without waiting).
func apiClient(page playwright.Page, waitTokenS float64) *discord.Client {
	var token string
	if waitTokenS > 0 {
		token = discord.WaitForToken(
			page,
			time.Duration(waitTokenS*float64(time.Second)),
			400*time.Millisecond,
		)
	} else {
		token = discord.LocalToken(page)
	}
	if token == "" {
		return nil
	}
	return &discord.Client{Token: token}
}

// apiMessages fetches recent messages through the shared Discord API reader.
// The bool is false when no token is available or the request fails.
func apiMessages(page playwright.Page, channelID string, limit int, waitTokenS float64) ([]discord.APIMessage, bool) {
	if page == nil || channelID == "" {
		return nil, false
	}
	client := apiClient(page, waitTokenS)
	if client == nil {
		return nil, false
	}
	msgs, err := client.APIMessages(context.Background(), channelID, limit)
	if err != nil {
		return nil, false
	}
	if msgs == nil {
		msgs = []discord.APIMessage{}
	}
	return msgs, true
}

// apiMessagesRaw is apiMessages with the raw interaction block kept: the shared
// APIMessage does not model it, and it is the honest way to identify the app's
// answer.
func apiMessagesRaw(page playwright.Page, channelID string, limit int, waitTokenS float64) ([]rawAPIMessage, bool) {
	if page == nil || channelID == "" {
		return nil, false
	}
	if limit <= 0 {
		limit = 10
	}
	client := apiClient(page, waitTokenS)
	if client == nil {
		return nil, false
	}
	path := fmt.Sprintf("/channels/%s/messages?limit=%d", channelID, limit)
	status, data, err := client.Request(context.Background(), http.MethodGet, path, nil)
	if err != nil || status != http.StatusOK || len(data) == 0 {
		return nil, false
	}
	var msgs []rawAPIMessage
	if err := json.Unmarshal(data, &msgs); err != nil {
		return nil, false
	}
	if msgs == nil {
		msgs = []rawAPIMessage{}
	}
	return msgs, true
}

// newestID returns the highest message id in the channel right now, 0 if it
// cannot be read. The API is authoritative; the rendered list is consulted only
// when the API is blind and the open page really is the channel in question.
func newestID(page playwright.Page, channelID string) int64 {
	ids := []int64{0}
	if channelID != "" {
		if msgs, ok := apiMessages(page, channelID, 5, 2.0); ok {
			for i := range msgs {
				if n, err := strconv.ParseInt(msgs[i].ID, 10, 64); err == nil {
					ids = append(ids, n)
				}
			}
		}
	}
	if len(ids) == 1 && channelID != "" && page != nil && strings.Contains(page.URL(), channelID) {
		if msgs, err := reading.ReadMessages(page, nil); err == nil {
			for i := range msgs {
				if msgs[i].ID == "" {
					continue
				}
				if n, err := strconv.ParseInt(msgs[i].ID, 10, 64); err == nil {
					ids = append(ids, n)
				}
			}
		}
	}
	maxID := int64(0)
	for _, id := range ids {
		if id > maxID {
			maxID = id
		}
	}
	return maxID
}
func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}
func valueString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}
func interactionUserID(interaction map[string]any) (string, bool) {
	rawUser, ok := interaction["user"]
	if !ok || rawUser == nil {
		return "", false
	}
	user, ok := rawUser.(map[string]any)
	if !ok {
		return "", false
	}
	rawID, ok := user["id"]
	if !ok || rawID == nil {
		return "", false
	}
	return valueString(rawID), true
}
func replyFromMessage(msg discord.Message) *Reply {
	return &Reply{Message: msg}
}

type confirmInvocationOptions struct {
	sinceID    int64
	timeoutS   float64
	pollMs     int
	botGraceMs int
	seenNotes  map[string]struct{}
}

// confirmInvocation waits for the app's answer and returns it.
//
// The reply is identified the way Discord identifies it: it carries an
// interaction block naming the command and the account that invoked it. That
// keeps a busy channel honest -- a relay bot posting on its own schedule is a
// new bot message too, and counting one of those as the answer is the false
// positive a looser check produces.
//
// Apps that answer without that block still get their reply returned, but only
// after bot_grace_ms spent waiting for an interaction-tagged one, and the result
// says which of the two it was (Match).
//
// An ephemeral answer -- a cooldown refusal, a permission error -- is checked
// for on every pass too, because it is the only answer some commands give and
// it never reaches the channel endpoint. It comes back with match="ephemeral",
// Ephemeral=true, and the app's own text in Content.
func confirmInvocation(page playwright.Page, channelID, command string, opts confirmInvocationOptions) *Reply {
	me := ""
	if client := apiClient(page, 8); client != nil {
		if user, ok := client.WhoAmI(context.Background()); ok {
			me = user.ID
		}
	}
	waited := 0.0
	var candidate *Reply
	candidateAt := 0.0

	for {
		notes, _ := reading.EphemeralMessages(page)
		for _, note := range notes {
			nid := note.ID
			if nid == "" || !isDigits(nid) {
				continue
			}
			if _, seen := opts.seenNotes[nid]; seen {
				continue
			}
			noteID, err := strconv.ParseInt(nid, 10, 64)
			if err != nil || noteID <= opts.sinceID {
				continue
			}
			return &Reply{
				Message: discord.Message{
					ID:      nid,
					Author:  "discord",
					Content: note.Content,
				},
				Ephemeral: true,
				Match:     "ephemeral",
				Text:      note.Text,
			}
		}

		if msgs, ok := apiMessagesRaw(page, channelID, 10, 0); ok {
			for i := range msgs {
				msg := &msgs[i]
				mid := msg.ID
				if mid == "" {
					continue
				}
				midInt, err := strconv.ParseInt(mid, 10, 64)
				if err != nil || midInt <= opts.sinceID {
					continue
				}
				flat := discord.FlattenAPIMessage(msg.APIMessage)
				if len(msg.Interaction) > 0 {
					invokedBy, hasInvokedBy := interactionUserID(msg.Interaction)
					name := valueString(msg.Interaction["name"])
					if name != "" && sameCommand(name, command) &&
						(!hasInvokedBy || me == "" || invokedBy == me) {
						reply := replyFromMessage(flat)
						reply.Interaction = &Interaction{
							Name: name,
							ID:   valueString(msg.Interaction["id"]),
						}
						reply.Match = "interaction"
						return reply
					}
				}
				if msg.Author != nil && msg.Author.Bot && candidate == nil {
					reply := replyFromMessage(flat)
					reply.Match = "bot"
					candidate = reply
					candidateAt = waited
				}
			}
		}

		if candidate != nil && waited-candidateAt >= float64(opts.botGraceMs) {
			return candidate
		}
		if waited >= opts.timeoutS*1000 {
			return candidate
		}
		page.WaitForTimeout(float64(opts.pollMs))
		waited += float64(opts.pollMs)
	}
}

// reprString formats a string as a single-quoted literal for the error and
// stderr messages that include one.
func reprString(s string) string {
	escaped := strings.ReplaceAll(s, "\\", "\\\\")
	escaped = strings.ReplaceAll(escaped, "'", "\\'")
	escaped = strings.ReplaceAll(escaped, "\n", "\\n")
	escaped = strings.ReplaceAll(escaped, "\r", "\\r")
	escaped = strings.ReplaceAll(escaped, "\t", "\\t")
	return "'" + escaped + "'"
}
