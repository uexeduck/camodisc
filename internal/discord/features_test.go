package discord

import (
	"encoding/json"
	"testing"
)

func TestDecodeGuilds(t *testing.T) {
	data := json.RawMessage(`[
		{"id":"1111111111111111111","name":"example-guild","icon":"abc123"},
		{"id":"999","name":"other","icon":null}
	]`)
	guilds, err := decodeGuilds(data)
	if err != nil {
		t.Fatalf("decodeGuilds: %v", err)
	}
	if len(guilds) != 2 {
		t.Fatalf("len = %d, want 2", len(guilds))
	}
	if guilds[0].ID != "1111111111111111111" || guilds[0].Name != "example-guild" || guilds[0].Icon != "abc123" {
		t.Errorf("guilds[0] = %#v", guilds[0])
	}
	if guilds[1].ID != "999" || guilds[1].Name != "other" || guilds[1].Icon != "" {
		t.Errorf("guilds[1] = %#v", guilds[1])
	}

	empty, err := decodeGuilds(json.RawMessage(`[]`))
	if err != nil || empty == nil || len(empty) != 0 {
		t.Errorf("empty = %#v err=%v, want non-nil empty slice", empty, err)
	}
	blank, err := decodeGuilds(nil)
	if err != nil || blank == nil || len(blank) != 0 {
		t.Errorf("blank = %#v err=%v, want non-nil empty slice", blank, err)
	}
}

func TestDecodeChannels(t *testing.T) {
	data := json.RawMessage(`[
		{"id":"2222222222222222222","name":"g9","type":0,"parent_id":null,"nsfw":false,"topic":"general chat"},
		{"id":"200","name":"forum","type":15,"parent_id":"100","nsfw":true}
	]`)
	channels, err := decodeChannels(data)
	if err != nil {
		t.Fatalf("decodeChannels: %v", err)
	}
	if len(channels) != 2 {
		t.Fatalf("len = %d, want 2", len(channels))
	}
	first := channels[0]
	if first.ID != "2222222222222222222" || first.Name != "g9" || first.Type != 0 ||
		first.ParentID != "" || first.NSFW || first.Topic != "general chat" {
		t.Errorf("channels[0] = %#v", first)
	}
	second := channels[1]
	if second.ID != "200" || second.Type != 15 || second.ParentID != "100" || !second.NSFW || second.Topic != "" {
		t.Errorf("channels[1] = %#v", second)
	}

	empty, err := decodeChannels(json.RawMessage(`[]`))
	if err != nil || empty == nil || len(empty) != 0 {
		t.Errorf("empty = %#v err=%v, want non-nil empty slice", empty, err)
	}
}

func TestDecodeSearchMessagesGroupedFlatten(t *testing.T) {
	data := json.RawMessage(`{
		"total_results": 3,
		"messages": [
			[
				{"id":"1001","content":"camodisc first","author":{"id":"42","username":"ann","global_name":"Ann"},"channel_id":"c1"},
				{"id":"1002","content":"camodisc second","author":{"id":"43","username":"bob"},"channel_id":"c1"}
			],
			[
				{"id":"1003","content":"camodisc third","author":{"id":"42","username":"ann","global_name":"Ann"},"channel_id":"c2"}
			]
		]
	}`)
	total, msgs, err := decodeSearchMessages(data)
	if err != nil {
		t.Fatalf("decodeSearchMessages: %v", err)
	}
	if total != 3 {
		t.Errorf("total = %d, want 3", total)
	}
	if len(msgs) != 3 {
		t.Fatalf("len(msgs) = %d, want 3", len(msgs))
	}
	wantIDs := []string{"1001", "1002", "1003"}
	wantAuthors := []string{"Ann", "bob", "Ann"}
	wantContent := []string{"camodisc first", "camodisc second", "camodisc third"}
	for i := range msgs {
		if msgs[i].ID != wantIDs[i] || msgs[i].Author != wantAuthors[i] || msgs[i].Content != wantContent[i] {
			t.Errorf("msgs[%d] = %#v, want id=%s author=%s content=%s",
				i, msgs[i], wantIDs[i], wantAuthors[i], wantContent[i])
		}
		if msgs[i].Source != "api" {
			t.Errorf("msgs[%d].Source = %q, want api", i, msgs[i].Source)
		}
	}
}

func TestDecodeSearchMessagesMissingFields(t *testing.T) {
	total, msgs, err := decodeSearchMessages(json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("decodeSearchMessages empty object: %v", err)
	}
	if total != 0 || msgs == nil || len(msgs) != 0 {
		t.Errorf("total=%d msgs=%#v, want 0 and non-nil empty", total, msgs)
	}

	// Groups containing an empty message object and a null entry should still
	// flatten without panicking.
	total, msgs, err = decodeSearchMessages(json.RawMessage(`{"total_results":2,"messages":[[{},null],[]]}`))
	if err != nil {
		t.Fatalf("decodeSearchMessages sparse: %v", err)
	}
	if total != 2 || len(msgs) != 2 {
		t.Errorf("total=%d len=%d, want 2 and 2", total, len(msgs))
	}

	blankTotal, blankMsgs, err := decodeSearchMessages(nil)
	if err != nil || blankTotal != 0 || blankMsgs == nil || len(blankMsgs) != 0 {
		t.Errorf("blank total=%d msgs=%#v err=%v", blankTotal, blankMsgs, err)
	}
}

func TestDecodeThreadCreateResponse(t *testing.T) {
	data := json.RawMessage(`{
		"id":"1600000000000000001",
		"type":11,
		"guild_id":"1111111111111111111",
		"parent_id":"2222222222222222222",
		"name":"camodisc feature probe thread",
		"thread_metadata":{
			"archived":false,
			"auto_archive_duration":60,
			"archive_timestamp":"2026-12-24T04:00:00.000000+00:00",
			"locked":false
		}
	}`)
	thread, err := decodeThread(data)
	if err != nil {
		t.Fatalf("decodeThread: %v", err)
	}
	if thread.ID != "1600000000000000001" {
		t.Errorf("ID = %q", thread.ID)
	}
	if thread.Name != "camodisc feature probe thread" {
		t.Errorf("Name = %q", thread.Name)
	}
	if thread.ParentID != "2222222222222222222" {
		t.Errorf("ParentID = %q", thread.ParentID)
	}
	if thread.Archived {
		t.Errorf("Archived = true, want false")
	}
	if thread.ArchiveTimestamp != "2026-12-24T04:00:00.000000+00:00" {
		t.Errorf("ArchiveTimestamp = %q", thread.ArchiveTimestamp)
	}

	archived, err := decodeThread(json.RawMessage(`{
		"id":"2","name":"old","parent_id":"3",
		"thread_metadata":{"archived":true,"archive_timestamp":"2026-12-01T00:00:00+00:00"}
	}`))
	if err != nil {
		t.Fatalf("decodeThread archived: %v", err)
	}
	if !archived.Archived || archived.ArchiveTimestamp != "2026-12-01T00:00:00+00:00" {
		t.Errorf("archived = %#v", archived)
	}

	if _, err := decodeThread(nil); err == nil {
		t.Errorf("decodeThread(nil) expected error, got nil")
	}
}

func TestDecodeActiveThreads(t *testing.T) {
	data := json.RawMessage(`{
		"threads":[
			{"id":"10","name":"alpha","parent_id":"2222222222222222222",
			 "thread_metadata":{"archived":false,"archive_timestamp":"2026-12-24T04:00:00+00:00"}},
			{"id":"11","name":"beta","parent_id":"2222222222222222222"}
		],
		"members":[{"id":"10","user_id":"42"}],
		"has_more":false
	}`)
	threads, err := decodeActiveThreads(data)
	if err != nil {
		t.Fatalf("decodeActiveThreads: %v", err)
	}
	if len(threads) != 2 {
		t.Fatalf("len = %d, want 2", len(threads))
	}
	if threads[0].ID != "10" || threads[0].Name != "alpha" || threads[0].ParentID != "2222222222222222222" ||
		threads[0].Archived || threads[0].ArchiveTimestamp != "2026-12-24T04:00:00+00:00" {
		t.Errorf("threads[0] = %#v", threads[0])
	}
	if threads[1].ID != "11" || threads[1].Name != "beta" || threads[1].Archived || threads[1].ArchiveTimestamp != "" {
		t.Errorf("threads[1] = %#v", threads[1])
	}

	empty, err := decodeActiveThreads(json.RawMessage(`{}`))
	if err != nil || empty == nil || len(empty) != 0 {
		t.Errorf("empty = %#v err=%v, want non-nil empty slice", empty, err)
	}
}

func TestDecodeActiveThreadsFromMessages(t *testing.T) {
	data := json.RawMessage(`[
		{"id":"2001","type":18,"content":"new thread",
		 "thread":{"id":"2001","name":"new thread","parent_id":"2222222222222222222",
		   "thread_metadata":{"archived":false,"archive_timestamp":"2026-12-24T04:00:00+00:00"}}},
		{"id":"2002","type":18,"content":"old thread",
		 "thread":{"id":"2002","name":"old thread","parent_id":"2222222222222222222",
		   "thread_metadata":{"archived":true,"archive_timestamp":"2026-12-01T04:00:00+00:00"}}},
		{"id":"2003","type":0,"content":"plain"},
		{"id":"2004","type":18,"thread":{"id":"2001","name":"dup","parent_id":"2222222222222222222"}}
	]`)
	threads, err := decodeActiveThreadsFromMessages(data)
	if err != nil {
		t.Fatalf("decodeActiveThreadsFromMessages: %v", err)
	}
	if len(threads) != 1 {
		t.Fatalf("len = %d, want 1 (%#v)", len(threads), threads)
	}
	if threads[0].ID != "2001" || threads[0].Name != "new thread" || threads[0].Archived {
		t.Errorf("threads[0] = %#v", threads[0])
	}
	if threads[0].ParentID != "2222222222222222222" || threads[0].ArchiveTimestamp != "2026-12-24T04:00:00+00:00" {
		t.Errorf("threads[0] metadata = %#v", threads[0])
	}

	empty, err := decodeActiveThreadsFromMessages(json.RawMessage(`[]`))
	if err != nil || empty == nil || len(empty) != 0 {
		t.Errorf("empty = %#v err=%v, want non-nil empty slice", empty, err)
	}
}

func TestSnapAutoArchiveDuration(t *testing.T) {
	cases := []struct {
		in   int
		want int
	}{
		{-5, 60},
		{0, 60},
		{1, 60},
		{60, 60},
		{100, 60},
		{749, 60},
		{750, 60}, // tie favours shorter
		{751, 1440},
		{1440, 1440},
		{2880, 1440}, // tie favours shorter
		{2881, 4320},
		{4320, 4320},
		{7200, 4320}, // tie favours shorter
		{7201, 10080},
		{10080, 10080},
		{50000, 10080},
	}
	for _, tc := range cases {
		if got := SnapAutoArchiveDuration(tc.in); got != tc.want {
			t.Errorf("SnapAutoArchiveDuration(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}
