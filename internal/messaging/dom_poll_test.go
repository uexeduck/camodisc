package messaging

import (
	"context"
	"strings"
	"testing"

	"github.com/uexeduck/camodisc/internal/discord"
)

func TestDomPollDurationMapping(t *testing.T) {
	cases := []struct {
		hours int
		label string
		want  int
	}{
		{0, "24 hours", 24},
		{-5, "24 hours", 24},
		{1, "1 hour", 1},
		{2, "1 hour", 1},
		{3, "4 hours", 4},
		{4, "4 hours", 4},
		{6, "4 hours", 4}, // tie between 4 and 8 favours shorter
		{7, "8 hours", 8},
		{8, "8 hours", 8},
		{12, "8 hours", 8},
		{20, "24 hours", 24},
		{24, "24 hours", 24},
		{30, "24 hours", 24},
		{36, "24 hours", 24},
		{48, "24 hours", 24}, // tie between 24 and 72 favours shorter
		{50, "3 days", 72},
		{60, "3 days", 72},
		{72, "3 days", 72},
		{100, "3 days", 72},
		{168, "1 week", 168},
		{200, "1 week", 168},
		{336, "2 weeks", 336},
		{400, "2 weeks", 336},
	}
	labels := make(map[string]int, len(domPollDurationOptions))
	for _, opt := range domPollDurationOptions {
		labels[opt.Label] = opt.Hours
	}
	for _, tc := range cases {
		got := selectPollDuration(tc.hours)
		if got.Label != tc.label || got.Hours != tc.want {
			t.Errorf(
				"selectPollDuration(%d) = %+v, want label %q hours %d",
				tc.hours, got, tc.label, tc.want,
			)
		}
		if mapped, ok := labels[got.Label]; !ok || mapped != tc.want {
			t.Errorf(
				"mapped duration option %q not in UI options with hours %d",
				got.Label, tc.want,
			)
		}
	}
}

func TestDomPollAnswerRowMapping(t *testing.T) {
	valid := []struct {
		ids  []int
		rows int
		want []int
	}{
		{[]int{1}, 2, []int{0}},
		{[]int{2}, 2, []int{1}},
		{[]int{1, 3}, 3, []int{0, 2}},
		{[]int{3, 1}, 3, []int{2, 0}},
		{[]int{10}, 10, []int{9}},
	}
	for _, tc := range valid {
		got, err := mapPollAnswerRows(tc.ids, tc.rows)
		if err != nil {
			t.Errorf("mapPollAnswerRows(%v, %d) err = %v", tc.ids, tc.rows, err)
			continue
		}
		if len(got) != len(tc.want) {
			t.Errorf("mapPollAnswerRows(%v, %d) = %v, want %v", tc.ids, tc.rows, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("mapPollAnswerRows(%v, %d) = %v, want %v", tc.ids, tc.rows, got, tc.want)
				break
			}
		}
	}

	invalid := []struct {
		name string
		ids  []int
		rows int
	}{
		{"empty ids", nil, 2},
		{"zero rows", []int{1}, 0},
		{"negative rows", []int{1}, -1},
		{"zero id", []int{0}, 2},
		{"negative id", []int{-1}, 2},
		{"id beyond rows", []int{3}, 2},
		{"duplicate id", []int{1, 1}, 2},
	}
	for _, tc := range invalid {
		if got, err := mapPollAnswerRows(tc.ids, tc.rows); err == nil {
			t.Errorf("%s: mapPollAnswerRows(%v, %d) = %v, want error", tc.name, tc.ids, tc.rows, got)
		}
	}
}

func TestDomPollEmojiSearchTerm(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{":sob:", "sob"},
		{"sob", "sob"},
		{" :RED_CIRCLE: ", "red_circle"},
		{"🔴", "red_circle"},
		{"🔵", "blue_circle"},
		{"✅", "white_check_mark"},
		{"👍", "thumbsup"},
		{"+1", "+1"},
		{"", ""},
	}
	for _, tc := range valid {
		got, err := pollEmojiSearchTerm(tc.in)
		if err != nil {
			t.Errorf("pollEmojiSearchTerm(%q) err = %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("pollEmojiSearchTerm(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	for _, in := range []string{"🦄", "::", "bad name", "a:b"} {
		if got, err := pollEmojiSearchTerm(in); err == nil {
			t.Errorf("pollEmojiSearchTerm(%q) = %q, want error", in, got)
		}
	}
}

func TestDomPollSpecValidation(t *testing.T) {
	valid, err := normalizePollUISpec(PollSpec{
		Content:  "  caption  ",
		Question: "  Pick one  ",
		Answers: []PollAnswerSpec{
			{Text: "  Red  ", Emoji: "🔴"},
			{Text: "Blue"},
		},
		DurationHours:    1,
		AllowMultiselect: true,
	})
	if err != nil {
		t.Fatalf("normalizePollUISpec valid err = %v", err)
	}
	if valid.Question != "Pick one" {
		t.Errorf("question = %q, want Pick one", valid.Question)
	}
	if valid.Content != "caption" {
		t.Errorf("content = %q, want caption", valid.Content)
	}
	if len(valid.Answers) != 2 || valid.Answers[0].Text != "Red" ||
		valid.Answers[0].Emoji != "🔴" || valid.Answers[1].Text != "Blue" {
		t.Errorf("answers = %+v", valid.Answers)
	}

	ten := make([]PollAnswerSpec, 10)
	for i := range ten {
		ten[i] = PollAnswerSpec{Text: "a"}
	}
	if _, err := normalizePollUISpec(PollSpec{Question: "Q?", Answers: ten}); err != nil {
		t.Errorf("normalizePollUISpec with 10 answers err = %v", err)
	}
	eleven := append(append([]PollAnswerSpec{}, ten...), PollAnswerSpec{Text: "a"})
	if _, err := normalizePollUISpec(PollSpec{Question: "Q?", Answers: eleven}); err == nil ||
		!strings.Contains(err.Error(), "at most 10") {
		t.Errorf("normalizePollUISpec with 11 answers err = %v, want max-10 error", err)
	}

	invalid := []struct {
		name string
		spec PollSpec
		want string
	}{
		{"empty question", PollSpec{Question: "   ", Answers: []PollAnswerSpec{{Text: "A"}}}, "question"},
		{"zero answers", PollSpec{Question: "Q?"}, "at least one answer"},
		{"empty answer", PollSpec{Question: "Q?", Answers: []PollAnswerSpec{{Text: "A"}, {Text: "  "}}}, "answer 2"},
		{"long question", PollSpec{Question: strings.Repeat("q", 301), Answers: []PollAnswerSpec{{Text: "A"}}}, "300"},
		{"long answer", PollSpec{Question: "Q?", Answers: []PollAnswerSpec{{Text: strings.Repeat("a", 56)}}}, "55"},
		{"unsupported emoji", PollSpec{Question: "Q?", Answers: []PollAnswerSpec{{Text: "A", Emoji: "🦄"}}}, "unsupported emoji"},
	}
	for _, tc := range invalid {
		if _, err := normalizePollUISpec(tc.spec); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: normalizePollUISpec err = %v, want substrings %q", tc.name, err, tc.want)
		}
	}
}

func TestDomPollUISnowflakeValidation(t *testing.T) {
	ctx := context.Background()
	validSpec := PollSpec{Question: "Q?", Answers: []PollAnswerSpec{{Text: "A"}}}
	cases := []struct {
		name string
		call func() error
		want string
	}{
		{
			"create poll bad channel",
			func() error {
				_, err := CreatePollUI(ctx, nil, "not-a-channel", validSpec, PollOptions{})
				return err
			},
			"not a channel id or URL",
		},
		{
			"create poll bad spec first",
			func() error {
				_, err := CreatePollUI(ctx, nil, "2222222222222222222", PollSpec{}, PollOptions{})
				return err
			},
			"question",
		},
		{
			"create poll nil page",
			func() error {
				_, err := CreatePollUI(ctx, nil, "2222222222222222222", validSpec, PollOptions{})
				return err
			},
			"nil page",
		},
		{
			"vote bad channel",
			func() error {
				return VotePollDOM(ctx, nil, "abc", "3333333333333333333", []int{1})
			},
			"not a channel id or URL",
		},
		{
			"vote bad message",
			func() error {
				return VotePollDOM(ctx, nil, "2222222222222222222", "abc", []int{1})
			},
			"messageID",
		},
		{
			"vote empty answers",
			func() error {
				return VotePollDOM(ctx, nil, "2222222222222222222", "3333333333333333333", nil)
			},
			"at least one answer id",
		},
		{
			"vote zero answer",
			func() error {
				return VotePollDOM(ctx, nil, "2222222222222222222", "3333333333333333333", []int{0})
			},
			"positive integer",
		},
		{
			"vote negative answer",
			func() error {
				return VotePollDOM(ctx, nil, "2222222222222222222", "3333333333333333333", []int{-2})
			},
			"positive integer",
		},
		{
			"vote too many answer id",
			func() error {
				return VotePollDOM(ctx, nil, "2222222222222222222", "3333333333333333333", []int{11})
			},
			"out of range",
		},
		{
			"vote duplicate answer",
			func() error {
				return VotePollDOM(ctx, nil, "2222222222222222222", "3333333333333333333", []int{1, 1})
			},
			"duplicate",
		},
		{
			"vote nil page",
			func() error {
				return VotePollDOM(ctx, nil, "2222222222222222222", "3333333333333333333", []int{1})
			},
			"nil page",
		},
		{
			"thread bad channel",
			func() error {
				_, err := CreateThreadUI(ctx, nil, "abc", "3333333333333333333", "name")
				return err
			},
			"not a channel id or URL",
		},
		{
			"thread bad message",
			func() error {
				_, err := CreateThreadUI(ctx, nil, "2222222222222222222", "12x", "name")
				return err
			},
			"messageID",
		},
		{
			"thread empty name",
			func() error {
				_, err := CreateThreadUI(ctx, nil, "2222222222222222222", "3333333333333333333", "   ")
				return err
			},
			"thread name is required",
		},
		{
			"thread long name",
			func() error {
				_, err := CreateThreadUI(ctx, nil, "2222222222222222222", "3333333333333333333", strings.Repeat("n", 101))
				return err
			},
			"100",
		},
		{
			"thread multiline name",
			func() error {
				_, err := CreateThreadUI(ctx, nil, "2222222222222222222", "3333333333333333333", "a\nb")
				return err
			},
			"single line",
		},
		{
			"thread nil page",
			func() error {
				_, err := CreateThreadUI(ctx, nil, "2222222222222222222", "3333333333333333333", "name")
				return err
			},
			"nil page",
		},
	}
	for _, tc := range cases {
		err := tc.call()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want error containing %q", tc.name, err, tc.want)
		}
	}
}

func TestDomPollFindNewestPollMessage(t *testing.T) {
	msgs := []discord.APIMessage{
		{ID: "100", Content: "old", Poll: &discord.Poll{Question: discord.PollQuestion{Text: "Q?"}}},
		{ID: "200", Content: "new", Poll: &discord.Poll{Question: discord.PollQuestion{Text: " Q? "}}},
		{ID: "300", Content: "other", Poll: &discord.Poll{Question: discord.PollQuestion{Text: "Other"}}},
		{ID: "400", Content: "no poll"},
		{ID: "bad", Poll: &discord.Poll{Question: discord.PollQuestion{Text: "Q?"}}},
	}
	got := findNewestPollMessage(msgs, "Q?")
	if got == nil {
		t.Fatal("findNewestPollMessage returned nil")
	}
	if got.ID != "200" || got.Content != "new" || got.Poll == nil {
		t.Errorf("findNewestPollMessage = %+v, want id 200 with poll", got)
	}
	if findNewestPollMessage(msgs, "missing") != nil {
		t.Error("findNewestPollMessage missing question returned non-nil")
	}
	if findNewestPollMessage(nil, "Q?") != nil {
		t.Error("findNewestPollMessage nil slice returned non-nil")
	}
}

func TestDomPollVoteSatisfied(t *testing.T) {
	poll := &discord.Poll{Results: &discord.PollResults{
		AnswerCounts: []discord.PollAnswerCount{
			{ID: 1, Count: 2, MeVoted: true},
			{ID: 2, Count: 0, MeVoted: false},
		},
	}}
	if !pollVoteSatisfied(poll, []domPollVoteTarget{
		{AnswerID: 1, BeforeCount: 1, Already: true},
	}) {
		t.Error("already-voted answer should satisfy target")
	}
	if pollVoteSatisfied(poll, []domPollVoteTarget{
		{AnswerID: 2, BeforeCount: 0},
	}) {
		t.Error("unvoted answer should not satisfy target")
	}
	poll.Results.AnswerCounts[1] = discord.PollAnswerCount{ID: 2, Count: 1, MeVoted: true}
	if !pollVoteSatisfied(poll, []domPollVoteTarget{
		{AnswerID: 2, BeforeCount: 0},
	}) {
		t.Error("voted answer with count+1 should satisfy target")
	}
	poll.Results.AnswerCounts[1] = discord.PollAnswerCount{ID: 2, Count: 1, MeVoted: false}
	if pollVoteSatisfied(poll, []domPollVoteTarget{{AnswerID: 2}}) {
		t.Error("answer without me_voted should not satisfy target")
	}
	if pollVoteSatisfied(nil, nil) || pollVoteSatisfied(&discord.Poll{}, nil) {
		t.Error("nil results should not satisfy target")
	}
}
