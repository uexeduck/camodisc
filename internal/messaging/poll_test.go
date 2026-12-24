package messaging

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestBuildPollPayloadWireShape(t *testing.T) {
	spec := PollSpec{
		Question: "  Pick one  ",
		Answers: []PollAnswerSpec{
			{Text: "Red", Emoji: "🔴"},
			{Text: "Blue"},
		},
		DurationHours:    0,
		AllowMultiselect: true,
	}
	payload, err := buildPollPayload(spec)
	if err != nil {
		t.Fatalf("buildPollPayload: %v", err)
	}
	if _, has := payload["content"]; has {
		t.Errorf("content key should be omitted when empty: %v", payload)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	var decoded struct {
		Content string `json:"content"`
		Poll    struct {
			Question struct {
				Text string `json:"text"`
			} `json:"question"`
			Answers          []map[string]any `json:"answers"`
			Duration         float64          `json:"duration"`
			AllowMultiselect bool             `json:"allow_multiselect"`
		} `json:"poll"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if decoded.Content != "" {
		t.Errorf("content = %q, want empty", decoded.Content)
	}
	if decoded.Poll.Question.Text != "Pick one" {
		t.Errorf("question.text = %q, want Pick one", decoded.Poll.Question.Text)
	}
	if DefaultPollDurationHours != 24 {
		t.Errorf("DefaultPollDurationHours = %d, want 24", DefaultPollDurationHours)
	}
	if decoded.Poll.Duration != 24 {
		t.Errorf("duration = %v, want 24 default", decoded.Poll.Duration)
	}
	if !decoded.Poll.AllowMultiselect {
		t.Errorf("allow_multiselect = false, want true")
	}
	if len(decoded.Poll.Answers) != 2 {
		t.Fatalf("answers = %v, want 2", decoded.Poll.Answers)
	}
	first, _ := decoded.Poll.Answers[0]["poll_media"].(map[string]any)
	if first["text"] != "Red" {
		t.Errorf("answer[0] text = %v, want Red", first["text"])
	}
	emoji, ok := first["emoji"].(map[string]any)
	if !ok || emoji["name"] != "🔴" {
		t.Errorf("answer[0] emoji = %v, want {name:🔴}", first["emoji"])
	}
	second, _ := decoded.Poll.Answers[1]["poll_media"].(map[string]any)
	if second["text"] != "Blue" {
		t.Errorf("answer[1] text = %v, want Blue", second["text"])
	}
	if _, has := second["emoji"]; has {
		t.Errorf("answer[1] must omit emoji key when empty: %v", second)
	}
	for i, ans := range decoded.Poll.Answers {
		if _, has := ans["answer_id"]; has {
			t.Errorf("answer[%d] must not send answer_id: %v", i, ans)
		}
	}

	// Explicit duration and content are carried through.
	payload, err = buildPollPayload(PollSpec{
		Content:       "poll intro",
		Question:      "Q?",
		Answers:       []PollAnswerSpec{{Text: "A"}},
		DurationHours: 1,
	})
	if err != nil {
		t.Fatalf("buildPollPayload explicit: %v", err)
	}
	if payload["content"] != "poll intro" {
		t.Errorf("content = %v, want poll intro", payload["content"])
	}
	poll := payload["poll"].(map[string]any)
	if poll["duration"] != 1 {
		t.Errorf("duration = %v, want 1", poll["duration"])
	}
	if poll["allow_multiselect"] != false {
		t.Errorf("allow_multiselect = %v, want false", poll["allow_multiselect"])
	}

	// Negative duration also falls back to the default.
	payload, err = buildPollPayload(PollSpec{
		Question:      "Q?",
		Answers:       []PollAnswerSpec{{Text: "A"}},
		DurationHours: -5,
	})
	if err != nil {
		t.Fatalf("buildPollPayload negative duration: %v", err)
	}
	if got := payload["poll"].(map[string]any)["duration"]; got != 24 {
		t.Errorf("negative duration = %v, want 24 default", got)
	}
}

func TestBuildPollPayloadValidation(t *testing.T) {
	eleven := make([]PollAnswerSpec, 11)
	for i := range eleven {
		eleven[i] = PollAnswerSpec{Text: "A"}
	}
	cases := []struct {
		name string
		spec PollSpec
	}{
		{"empty question", PollSpec{Answers: []PollAnswerSpec{{Text: "A"}}}},
		{"whitespace question", PollSpec{Question: "   ", Answers: []PollAnswerSpec{{Text: "A"}}}},
		{"no answers", PollSpec{Question: "Q?"}},
		{"empty answer text", PollSpec{Question: "Q?", Answers: []PollAnswerSpec{{Text: "  "}}}},
		{"too many answers", PollSpec{Question: "Q?", Answers: eleven}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := buildPollPayload(tc.spec); err == nil {
				t.Fatalf("buildPollPayload(%+v) succeeded, want error", tc.spec)
			}
		})
	}
}

func TestSnowflakeIDValidation(t *testing.T) {
	valid := []struct {
		in   any
		want string
	}{
		{"123", "123"},
		{" 456 ", "456"},
		{789, "789"},
	}
	for _, tc := range valid {
		got, err := validateSnowflake(tc.in, "messageID")
		if err != nil || got != tc.want {
			t.Errorf("validateSnowflake(%#v) = %q, %v; want %q, nil", tc.in, got, err, tc.want)
		}
	}
	invalid := []any{"", "   ", nil, "abc", "12x", "-1", "12 3", 1.5}
	for _, in := range invalid {
		if _, err := validateSnowflake(in, "messageID"); err == nil {
			t.Errorf("validateSnowflake(%#v) succeeded, want error", in)
		} else if !strings.Contains(err.Error(), "messageID") {
			t.Errorf("validateSnowflake(%#v) error = %q, want messageID named", in, err)
		}
	}

	if _, err := resolveChannelID("https://discord.com/channels/x/y"); err == nil {
		t.Error("resolveChannelID(bad URL) succeeded, want error")
	}
	if _, err := resolveChannelID(""); err == nil {
		t.Error("resolveChannelID(empty) succeeded, want error")
	}
	if id, err := resolveChannelID("https://discord.com/channels/1/2"); err != nil || id != "2" {
		t.Errorf("resolveChannelID(URL) = %q, %v; want 2", id, err)
	}
	if id, err := resolveChannelID("123"); err != nil || id != "123" {
		t.Errorf("resolveChannelID(id) = %q, %v; want 123", id, err)
	}
}

func TestPollAndPinValidationBeforeAPI(t *testing.T) {
	ctx := context.Background()
	if _, err := CreatePoll(ctx, nil, "https://discord.com/channels/1/2", PollSpec{}, PollOptions{}); err == nil ||
		!strings.Contains(err.Error(), "question") {
		t.Errorf("CreatePoll empty spec err = %v, want question validation", err)
	}
	if _, err := CreatePoll(ctx, nil, "not-a-channel", PollSpec{
		Question: "Q?", Answers: []PollAnswerSpec{{Text: "A"}},
	}, PollOptions{}); err == nil {
		t.Errorf("CreatePoll bad channel err = nil, want validation error")
	}

	voteCases := []struct {
		name      string
		channel   string
		message   string
		answerIDs []int
		want      string
	}{
		{"empty channel", "", "10", []int{1}, "channelID"},
		{"bad channel", "abc", "10", []int{1}, "channelID"},
		{"empty message", "1", "", []int{1}, "messageID"},
		{"bad message", "1", "12x", []int{1}, "messageID"},
		{"no answers", "1", "10", nil, "answer id"},
		{"zero answer", "1", "10", []int{0}, "answer id"},
		{"negative answer", "1", "10", []int{1, -2}, "answer id"},
	}
	for _, tc := range voteCases {
		t.Run("vote/"+tc.name, func(t *testing.T) {
			err := VotePoll(ctx, nil, tc.channel, tc.message, tc.answerIDs)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("VotePoll(%s, %s, %v) err = %v, want %q", tc.channel, tc.message, tc.answerIDs, err, tc.want)
			}
		})
	}

	if _, err := PollResults(ctx, nil, "", "10"); err == nil || !strings.Contains(err.Error(), "channelID") {
		t.Errorf("PollResults empty channel err = %v", err)
	}
	if _, err := PollResults(ctx, nil, "1", "abc"); err == nil || !strings.Contains(err.Error(), "messageID") {
		t.Errorf("PollResults bad message err = %v", err)
	}
	if _, err := PollVoters(ctx, nil, "1", "10", 0); err == nil || !strings.Contains(err.Error(), "answer id") {
		t.Errorf("PollVoters zero answer err = %v", err)
	}
	if err := PinMessage(ctx, nil, "1", ""); err == nil || !strings.Contains(err.Error(), "messageID") {
		t.Errorf("PinMessage empty message err = %v", err)
	}
	if err := UnpinMessage(ctx, nil, "", "10"); err == nil || !strings.Contains(err.Error(), "channelID") {
		t.Errorf("UnpinMessage empty channel err = %v", err)
	}
	if _, err := ListPins(ctx, nil, "x"); err == nil || !strings.Contains(err.Error(), "channelID") {
		t.Errorf("ListPins bad channel err = %v", err)
	}

	// Existing mutating functions validate message ids before touching the API.
	if _, err := ReplyTo(ctx, nil, "https://discord.com/channels/1/2", "", "hi"); err == nil ||
		!strings.Contains(err.Error(), "messageID") {
		t.Errorf("ReplyTo empty messageID err = %v", err)
	}
	if _, err := EditMessage(ctx, nil, "https://discord.com/channels/1/2", "not-a-number", "hi", EditMessageOptions{}); err == nil ||
		!strings.Contains(err.Error(), "messageID") {
		t.Errorf("EditMessage bad messageID err = %v", err)
	}
	if _, err := React(ctx, nil, "https://discord.com/channels/1/2", "", "x"); err == nil ||
		!strings.Contains(err.Error(), "messageID") {
		t.Errorf("React empty messageID err = %v", err)
	}
	if _, err := DeleteMessage(ctx, nil, "https://discord.com/channels/1/2", "abc"); err == nil ||
		!strings.Contains(err.Error(), "messageID") {
		t.Errorf("DeleteMessage bad messageID err = %v", err)
	}
	if _, err := DeleteMessages(ctx, nil, "https://discord.com/channels/1/2", []string{"10", "abc"}, DeleteMessagesOptions{}); err == nil ||
		!strings.Contains(err.Error(), "messageID") {
		t.Errorf("DeleteMessages batch validation err = %v", err)
	}
}
