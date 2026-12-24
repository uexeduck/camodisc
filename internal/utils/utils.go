// Package utils holds small helpers shared across the module.
package utils

import (
	"fmt"
	"strings"
	"unicode"
)

// zeroWidth is junk Discord's Slate editor inserts into empty nodes.
var zeroWidth = strings.NewReplacer(
	"\u200b", "",
	"\u200c", "",
	"\u200d", "",
	"\ufeff", "",
	"\u2060", "",
)

// Norm strips zero-width characters and surrounding whitespace.
func Norm(text string) string {
	return strings.TrimSpace(zeroWidth.Replace(text))
}

// ChannelURL builds a channel URL from a server (guild) id and channel id.
// Arguments may be ints or strings; they are formatted like Python's str().
func ChannelURL(serverID, channelID any) string {
	return fmt.Sprintf("https://discord.com/channels/%v/%v", serverID, channelID)
}

// ChannelRef holds the server and channel ids extracted from a channel URL.
type ChannelRef struct {
	ServerID  string
	ChannelID string
}

// isDigits reports whether s is non-empty and every character is a digit
// (matching Python's str.isdigit closely; note Python also accepts some
// non-decimal numeric chars such as superscripts, which Go's unicode.IsDigit
// does not).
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

// ParseChannelURL extracts server/channel ids from a channel URL.
//
// Both guild URLs (/channels/<guild>/<channel>) and DM URLs
// (/channels/@me/<channel>) parse; for DM URLs the ServerID is the literal
// "@me". Extra path segments after the channel id are ignored. This
// intentionally diverges from Python's parse_channel_url, which requires the
// first segment to be numeric and therefore rejects DM URLs.
//
// Returns (ChannelRef{}, false) for URLs that aren't channel links
// (e.g. /channels/@me with no channel id).
func ParseChannelURL(url string) (ChannelRef, bool) {
	text := url
	if idx := strings.Index(url, "/channels/"); idx >= 0 {
		text = url[idx+len("/channels/"):]
	}
	var parts []string
	for _, p := range strings.Split(text, "/") {
		if p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) >= 2 && (parts[0] == "@me" || isDigits(parts[0])) && isDigits(parts[1]) {
		return ChannelRef{ServerID: parts[0], ChannelID: parts[1]}, true
	}
	return ChannelRef{}, false
}

// MDStamp converts an ISO timestamp to 'YYYY-MM-DD HH:MM' (UTC), for human reading.
func MDStamp(ts string) string {
	if ts == "" {
		return "?"
	}
	runes := []rune(ts)
	if len(runes) > 16 {
		runes = runes[:16]
	}
	return strings.ReplaceAll(string(runes), "T", " ")
}

// ChannelIDOf accepts a channel id or a channel URL and returns the channel id.
// The second result is false when no channel id can be extracted.
func ChannelIDOf(channelOrURL any) (string, bool) {
	text := fmt.Sprint(channelOrURL)
	if isDigits(text) {
		return text, true
	}
	if parsed, ok := ParseChannelURL(text); ok {
		return parsed.ChannelID, true
	}
	return "", false
}
