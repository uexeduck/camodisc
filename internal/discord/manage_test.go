package discord

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestDecodeCreatedChannel(t *testing.T) {
	data := json.RawMessage(`{
		"id": "1586000000000000001",
		"name": "camodisc-probe-channels",
		"type": 0,
		"parent_id": null,
		"topic": "probe",
		"nsfw": false
	}`)
	ch, err := decodeChannel(data)
	if err != nil {
		t.Fatalf("decodeChannel: %v", err)
	}
	if ch.ID != "1586000000000000001" || ch.Name != "camodisc-probe-channels" ||
		ch.Type != 0 || ch.ParentID != "" || ch.Topic != "probe" || ch.NSFW {
		t.Errorf("channel = %#v", ch)
	}
	if _, err := decodeChannel(nil); err == nil {
		t.Errorf("decodeChannel(nil) expected error")
	}
}

func TestDecodeInviteNested(t *testing.T) {
	data := json.RawMessage(`{
		"code": "probeCode1",
		"channel": {"id": "2222222222222222222", "type": 0},
		"guild": {"id": "1111111111111111111"},
		"inviter": {"id": "4444444444444444444", "username": "alice"},
		"uses": 1,
		"max_uses": 1,
		"max_age": 3600,
		"temporary": false
	}`)
	inv, err := decodeInvite(data)
	if err != nil {
		t.Fatalf("decodeInvite: %v", err)
	}
	if inv.Code != "probeCode1" || inv.ChannelID != "2222222222222222222" ||
		inv.GuildID != "1111111111111111111" || inv.InviterID != "4444444444444444444" ||
		inv.Uses != 1 || inv.MaxUses != 1 || inv.MaxAge != 3600 || inv.Temporary {
		t.Errorf("invite = %#v", inv)
	}

	list, err := decodeInvites(json.RawMessage(`[` + string(data) + `]`))
	if err != nil || len(list) != 1 || list[0].Code != "probeCode1" {
		t.Errorf("decodeInvites = %#v err=%v", list, err)
	}
	empty, err := decodeInvites(json.RawMessage(`[]`))
	if err != nil || empty == nil || len(empty) != 0 {
		t.Errorf("empty invites = %#v err=%v", empty, err)
	}
}

func TestDecodeInviteFlatFallback(t *testing.T) {
	inv, err := decodeInvite(json.RawMessage(`{
		"code": "flat",
		"channel_id": "c1",
		"guild_id": "g1",
		"inviter_id": "u1",
		"uses": 2,
		"max_uses": 5,
		"max_age": 0,
		"temporary": true
	}`))
	if err != nil {
		t.Fatalf("decodeInvite flat: %v", err)
	}
	if inv.ChannelID != "c1" || inv.GuildID != "g1" || inv.InviterID != "u1" ||
		inv.Uses != 2 || inv.MaxUses != 5 || inv.MaxAge != 0 || !inv.Temporary {
		t.Errorf("invite = %#v", inv)
	}
}

func TestDecodeWebhookWithToken(t *testing.T) {
	data := json.RawMessage(`{
		"id": "1586000000000000002",
		"name": "camodisc-probe-hook",
		"channel_id": "1586000000000000001",
		"guild_id": "1111111111111111111",
		"token": "webhookTokenSecret"
	}`)
	wh, err := decodeWebhook(data)
	if err != nil {
		t.Fatalf("decodeWebhook: %v", err)
	}
	if wh.ID != "1586000000000000002" || wh.Name != "camodisc-probe-hook" ||
		wh.ChannelID != "1586000000000000001" || wh.GuildID != "1111111111111111111" ||
		wh.Token != "webhookTokenSecret" {
		t.Errorf("webhook = %#v", wh)
	}
	hooks, err := decodeWebhooks(json.RawMessage(`[` + string(data) + `]`))
	if err != nil || len(hooks) != 1 || hooks[0].Token != "webhookTokenSecret" {
		t.Errorf("decodeWebhooks = %#v err=%v", hooks, err)
	}
}

func TestDecodeAuditLogPage(t *testing.T) {
	data := json.RawMessage(`{
		"audit_log_entries": [
			{
				"id": "1586000000000000003",
				"action_type": 10,
				"user_id": "4444444444444444444",
				"target_id": "2222222222222222222",
				"changes": [
					{"key": "name", "old_value": "g9", "new_value": "general"}
				]
			},
			{
				"id": "1586000000000000004",
				"action_type": 11,
				"user_id": "4444444444444444444",
				"target_id": "1586000000000000001"
			}
		],
		"users": [{"id": "4444444444444444444", "username": "alice"}]
	}`)
	entries, total, err := decodeAuditLog(data)
	if err != nil {
		t.Fatalf("decodeAuditLog: %v", err)
	}
	if len(entries) != 2 || total != 2 {
		t.Fatalf("len=%d total=%d, want 2 and 2", len(entries), total)
	}
	if entries[0].ID != "1586000000000000003" || entries[0].ActionType != 10 ||
		entries[0].UserID != "4444444444444444444" || entries[0].TargetID != "2222222222222222222" {
		t.Errorf("entries[0] = %#v", entries[0])
	}
	if len(entries[0].Changes) != 1 || entries[0].Changes[0].Key != "name" ||
		string(entries[0].Changes[0].Old) != `"g9"` || string(entries[0].Changes[0].New) != `"general"` {
		t.Errorf("changes = %#v", entries[0].Changes)
	}
	if entries[1].Changes == nil || len(entries[1].Changes) != 0 {
		t.Errorf("entries[1].Changes = %#v, want non-nil empty", entries[1].Changes)
	}

	entries, total, err = decodeAuditLog(json.RawMessage(`{"audit_log_entries":[],"total":7}`))
	if err != nil || len(entries) != 0 || total != 7 || entries == nil {
		t.Errorf("explicit total: entries=%#v total=%d err=%v", entries, total, err)
	}
}

func TestDecodeGroupDMRecipients(t *testing.T) {
	data := json.RawMessage(`{
		"id": "1586000000000000005",
		"type": 3,
		"recipients": [
			{"id": "3333333333333333333", "username": "alt", "global_name": "Alt"},
			{"id": "42", "username": "other", "global_name": null}
		]
	}`)
	dm, err := decodeGroupDM(data)
	if err != nil {
		t.Fatalf("decodeGroupDM: %v", err)
	}
	if dm.ID != "1586000000000000005" || dm.Type != 3 || len(dm.Recipients) != 2 {
		t.Fatalf("group dm = %#v", dm)
	}
	if dm.Recipients[0].ID != "3333333333333333333" || dm.Recipients[0].Username != "alt" ||
		dm.Recipients[0].GlobalName != "Alt" {
		t.Errorf("recipient[0] = %#v", dm.Recipients[0])
	}
	if dm.Recipients[1].GlobalName != "" {
		t.Errorf("recipient[1].GlobalName = %q, want empty for null", dm.Recipients[1].GlobalName)
	}
}

func TestDecodeReactionUsers(t *testing.T) {
	data := json.RawMessage(`[
		{"id": "4444444444444444444", "username": "alice", "global_name": "Alice"},
		{"id": "3333333333333333333", "username": "alt"}
	]`)
	users, err := decodeUserSummaries(data)
	if err != nil {
		t.Fatalf("decodeUserSummaries: %v", err)
	}
	if len(users) != 2 || users[0].ID != "4444444444444444444" ||
		users[0].Username != "alice" || users[0].GlobalName != "Alice" ||
		users[1].GlobalName != "" {
		t.Errorf("users = %#v", users)
	}
	empty, err := decodeUserSummaries(json.RawMessage(`[]`))
	if err != nil || empty == nil || len(empty) != 0 {
		t.Errorf("empty users = %#v err=%v", empty, err)
	}
}

func TestBuildChannelEditPayload(t *testing.T) {
	topic := "probe"
	spec := ChannelEdit{Topic: &topic}
	payload, err := buildChannelEditPayload(spec)
	if err != nil {
		t.Fatalf("buildChannelEditPayload: %v", err)
	}
	if payload["topic"] != "probe" || len(payload) != 1 {
		t.Errorf("payload = %#v", payload)
	}
	if _, err := buildChannelEditPayload(ChannelEdit{}); err == nil {
		t.Errorf("empty edit expected error")
	}
	empty := "  "
	if _, err := buildChannelEditPayload(ChannelEdit{Name: &empty}); err == nil {
		t.Errorf("blank name expected error")
	}
	badParent := "abc"
	if _, err := buildChannelEditPayload(ChannelEdit{ParentID: &badParent}); err == nil {
		t.Errorf("bad parentID expected error")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func response(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestThreadMemberAndArchiveHTTP(t *testing.T) {
	var calls []string
	client := &Client{
		Token: "test-token",
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			var body []byte
			if r.Body != nil {
				body, _ = io.ReadAll(r.Body)
			}
			calls = append(calls, r.Method+" "+r.URL.Path+" "+string(body))
			if strings.Contains(r.URL.Path, "/thread-members/") {
				return response(http.StatusNoContent, ""), nil
			}
			return response(http.StatusOK, `{"id":"7777777777777777777","type":11}`), nil
		})},
	}
	ctx := context.Background()

	if err := client.AddThreadMember(ctx, "7777777777777777777", "3333333333333333333"); err != nil {
		t.Fatalf("AddThreadMember: %v", err)
	}
	if err := client.RemoveThreadMember(ctx, "7777777777777777777", "3333333333333333333"); err != nil {
		t.Fatalf("RemoveThreadMember: %v", err)
	}
	if err := client.ArchiveThread(ctx, "7777777777777777777", true, false); err != nil {
		t.Fatalf("ArchiveThread: %v", err)
	}
	if len(calls) != 3 {
		t.Fatalf("calls = %#v, want 3", calls)
	}
	if calls[0] != "PUT /api/v9/channels/7777777777777777777/thread-members/3333333333333333333 " {
		t.Errorf("add call = %q", calls[0])
	}
	if calls[1] != "DELETE /api/v9/channels/7777777777777777777/thread-members/3333333333333333333 " {
		t.Errorf("remove call = %q", calls[1])
	}
	if !strings.HasPrefix(calls[2], "PATCH /api/v9/channels/7777777777777777777 ") {
		t.Errorf("archive call = %q", calls[2])
	}
	if !strings.Contains(calls[2], `"archived":true`) || !strings.Contains(calls[2], `"locked":false`) {
		t.Errorf("archive payload = %q", calls[2])
	}
	if strings.Contains(calls[2], `"invitable"`) {
		t.Errorf("archive payload should omit invitable on public threads: %q", calls[2])
	}
}

func TestManageValidationShortCircuits(t *testing.T) {
	ctx := context.Background()
	client := &Client{Token: "test-token"}
	if _, err := client.CreateChannel(ctx, "bad", ChannelSpec{Name: "x"}); err == nil {
		t.Errorf("CreateChannel bad guild expected error")
	}
	if _, err := client.CreateChannel(ctx, "123", ChannelSpec{Name: "  "}); err == nil {
		t.Errorf("CreateChannel blank name expected error")
	}
	if err := client.DeleteChannel(ctx, "abc"); err == nil {
		t.Errorf("DeleteChannel bad id expected error")
	}
	if _, err := client.CreateInvite(ctx, "123", InviteSpec{MaxUses: -1}); err == nil {
		t.Errorf("CreateInvite negative max uses expected error")
	}
	if err := client.RevokeInvite(ctx, " "); err == nil {
		t.Errorf("RevokeInvite empty code expected error")
	}
	if _, err := client.ListReactions(ctx, "123", "456", " ", 10); err == nil {
		t.Errorf("ListReactions blank emoji expected error")
	}
	if err := client.RemoveVotePoll(ctx, "123", "abc"); err == nil {
		t.Errorf("RemoveVotePoll bad message id expected error")
	}
	if _, err := client.CreateGroupDM(ctx, nil); err == nil {
		t.Errorf("CreateGroupDM no recipients expected error")
	}
}
