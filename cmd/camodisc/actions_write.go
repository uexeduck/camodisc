package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/uexeduck/camodisc/internal/browser"
	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/messaging"
	"github.com/uexeduck/camodisc/internal/reading"
	"github.com/uexeduck/camodisc/internal/slash"
	"github.com/uexeduck/camodisc/internal/utils"
	"io"
	"strconv"
	"strings"
)

// --- send / attach ---------------------------------------------------------

func (a *app) runSend(ctx context.Context) error {
	o := a.opts
	url := firstNonEmpty(o.send, o.url)
	if o.text == "" && len(o.attach) == 0 {
		return failf("--send requires --text")
	}
	if a.daemon != nil {
		msg, err := a.daemon.Send(ctx, url, o.text)
		if err != nil {
			return err
		}
		if msg == nil {
			return failf("Could not place the text in the composer; nothing was sent.")
		}
		fmt.Fprintf(a.out, "Sent %s as %s: %s\n", msg.ID, msg.Author, reprString(msg.Content))
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		msg, err := messaging.SendMessage(ctx, s.Page, url, o.text, messaging.SendMessageOptions{})
		if err != nil {
			return err
		}
		if msg == nil {
			return failf("Could not place the text in the composer; nothing was sent.")
		}
		fmt.Fprintf(a.out, "Sent %s as %s: %s\n", msg.ID, msg.Author, reprString(msg.Content))
		return nil
	})
}
func (a *app) runAttach(ctx context.Context) error {
	o := a.opts
	url := firstNonEmpty(o.send, o.url)
	if url == "" {
		return failf("--attach requires --send URL")
	}
	files := []string(o.attach)
	if a.daemon != nil {
		if err := a.daemon.Attach(ctx, url, files); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Uploaded %d file(s) to %s\n", len(files), url)
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		ok, err := messaging.AttachFiles(ctx, s.Page, url, files, messaging.AttachOptions{Text: o.text})
		if err != nil {
			return err
		}
		if !ok {
			return failf("The upload was not confirmed in the channel; check before retrying to avoid a duplicate.")
		}
		newest, err := reading.ReadLatest(s.Page)
		if err != nil {
			return err
		}
		where := ""
		if newest != nil && newest.ID != "" {
			where = fmt.Sprintf(" as %s", newest.ID)
		}
		fmt.Fprintf(a.out, "Uploaded %d file(s) to %s%s\n", len(files), url, where)
		return nil
	})
}

// --- purge / delete-ids ----------------------------------------------------

func (a *app) runPurge(ctx context.Context) error {
	o := a.opts
	url := firstNonEmpty(o.purge, o.url)
	limit := o.limit
	if limit <= 0 {
		limit = 50
	}
	if a.daemon != nil {
		me, err := a.daemon.Whoami(ctx)
		if err != nil {
			return err
		}
		lim := limit
		msgs, err := a.daemon.Read(ctx, url, &lim, true)
		if err != nil {
			return err
		}
		var mine []daemonMessage
		for _, m := range msgs {
			if m.AuthorID != "" && me.ID != "" {
				if m.AuthorID == me.ID {
					mine = append(mine, m)
				}
				continue
			}
			if m.Author != "" && (m.Author == me.Username || m.Author == me.DisplayName) {
				mine = append(mine, m)
			}
		}
		if !o.yes {
			fmt.Fprintf(a.out, "Would delete %d message(s). Re-run with --yes to do it.\n", len(mine))
			for _, m := range mine {
				fmt.Fprintf(a.out, "  %s  %s\n", m.ID, reprString(truncRunes(m.Content, 60)))
			}
			return nil
		}
		ids := make([]string, 0, len(mine))
		for _, m := range mine {
			ids = append(ids, m.ID)
		}
		deleted, err := a.daemon.Delete(ctx, url, ids, true)
		failed := len(ids) - deleted
		if failed < 0 {
			failed = 0
		}
		if deleted > 0 || failed > 0 {
			fmt.Fprintf(a.out, "Deleted %d, failed %d\n", deleted, failed)
		}
		if err != nil {
			return err
		}
		if failed > 0 {
			return &silentExit{code: 1}
		}
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		client := &discord.Client{Token: browser.LocalToken(s.Page)}
		mine, err := client.MyMessages(ctx, url, limit)
		if err != nil {
			return err
		}
		if !o.yes {
			fmt.Fprintf(a.out, "Would delete %d message(s). Re-run with --yes to do it.\n", len(mine))
			for i := range mine {
				m := &mine[i]
				fmt.Fprintf(a.out, "  %s  %s\n", m.ID, reprString(truncRunes(m.Content, 60)))
			}
			return nil
		}
		ids := make([]string, 0, len(mine))
		for i := range mine {
			m := &mine[i]
			ids = append(ids, m.ID)
		}
		if o.domMode {
			return a.deleteIDsDOM(ctx, s, url, ids)
		}
		result, err := messaging.DeleteMessages[string](ctx, s.Page, url, ids, messaging.DeleteMessagesOptions{
			OnProgress: func(i, n int, mid string, ok bool) {
				status := "deleted"
				if !ok {
					status = "FAILED "
				}
				fmt.Fprintf(a.errOut, "[%d/%d] %s %s\n", i, n, status, mid)
			},
		})
		if len(result.Deleted) > 0 || len(result.Failed) > 0 {
			fmt.Fprintf(a.out, "Deleted %d, failed %d\n", len(result.Deleted), len(result.Failed))
		}
		if err != nil {
			return err
		}
		if len(result.Failed) > 0 {
			return &silentExit{code: 1}
		}
		return nil
	})
}
func (a *app) runDeleteIDs(ctx context.Context) error {
	o := a.opts
	url := firstNonEmpty(o.channel, o.purge, o.url, o.read)
	if url == "" {
		return failf("--delete-ids requires --channel URL")
	}
	ids := splitIDList(o.deleteIDs)
	if len(ids) == 0 {
		return failf("--delete-ids requires at least one message id")
	}
	if !o.yes {
		fmt.Fprintf(a.out, "Would delete %d message(s). Re-run with --yes to do it.\n", len(ids))
		return nil
	}
	if a.daemon != nil {
		deleted, err := a.daemon.Delete(ctx, url, ids, true)
		failed := len(ids) - deleted
		if failed < 0 {
			failed = 0
		}
		if deleted > 0 || failed > 0 {
			fmt.Fprintf(a.out, "Deleted %d, failed %d\n", deleted, failed)
		}
		if err != nil {
			return err
		}
		if failed > 0 {
			return &silentExit{code: 1}
		}
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		if o.domMode {
			return a.deleteIDsDOM(ctx, s, url, ids)
		}
		result, err := messaging.DeleteMessages[string](ctx, s.Page, url, ids, messaging.DeleteMessagesOptions{})
		if len(result.Deleted) > 0 || len(result.Failed) > 0 {
			fmt.Fprintf(a.out, "Deleted %d, failed %d\n", len(result.Deleted), len(result.Failed))
		}
		for _, failed := range result.Failed {
			fmt.Fprintf(a.errOut, "  failed: %s\n", failed)
		}
		if err != nil {
			return err
		}
		if len(result.Failed) > 0 {
			return &silentExit{code: 1}
		}
		return nil
	})
}

// deleteIDsDOM deletes each message through the DOM path, reporting the same
// "Deleted N, failed M" summary as the REST batch delete.
func (a *app) deleteIDsDOM(ctx context.Context, s *browser.Session, url string, ids []string) error {
	deleted := 0
	for _, id := range ids {
		if err := messaging.DeleteMessageDOM(ctx, s.Page, url, id); err != nil {
			fmt.Fprintf(a.errOut, "  failed: %s: %v\n", id, err)
			continue
		}
		deleted++
	}
	failed := len(ids) - deleted
	fmt.Fprintf(a.out, "Deleted %d, failed %d\n", deleted, failed)
	if failed > 0 {
		return &silentExit{code: 1}
	}
	return nil
}

// --- react / edit / reply / slash / typing ---------------------------------

func (a *app) runReact(ctx context.Context) error {
	o := a.opts
	url := actionURL(o)
	if url == "" {
		return failf("--react requires a channel URL (use --url or --read)")
	}
	if a.daemon != nil {
		msgID := o.messageID
		if msgID == "" {
			latest, err := a.daemon.Latest(ctx, url)
			if err != nil {
				return err
			}
			if latest == nil || latest.ID == "" {
				return failf("No messages.")
			}
			msgID = latest.ID
		}
		if err := a.daemon.React(ctx, url, msgID, o.react); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Reacted %s to %s\n", o.react, msgID)
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		msgID := o.messageID
		if msgID == "" {
			latest, err := reading.ReadLatest(s.Page, url)
			if err != nil {
				return err
			}
			if latest == nil || latest.ID == "" {
				return failf("No messages.")
			}
			msgID = latest.ID
		}
		if o.domMode {
			if err := messaging.ReactDOM(ctx, s.Page, url, msgID, o.react); err != nil {
				return err
			}
		} else {
			ok, err := messaging.React(ctx, s.Page, url, msgID, o.react)
			if err != nil {
				return err
			}
			if !ok {
				return failf("react failed")
			}
		}
		fmt.Fprintf(a.out, "Reacted %s to %s\n", o.react, msgID)
		return nil
	})
}
func (a *app) runUnreact(ctx context.Context) error {
	o := a.opts
	url := actionURL(o)
	if url == "" {
		return failf("--unreact requires a channel URL (use --url or --read)")
	}
	if a.daemon != nil {
		msgID := o.messageID
		if msgID == "" {
			latest, err := a.daemon.Latest(ctx, url)
			if err != nil {
				return err
			}
			if latest == nil || latest.ID == "" {
				return failf("No messages.")
			}
			msgID = latest.ID
		}
		if err := a.daemon.Unreact(ctx, url, msgID, o.unreact); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Unreacted %s from %s\n", o.unreact, msgID)
		return nil
	}
	channelID := ""
	if !o.domMode {
		var err error
		channelID, err = pollChannelID(url)
		if err != nil {
			return err
		}
	}
	return a.directDoc(func(s *browser.Session) error {
		msgID := o.messageID
		if msgID == "" {
			latest, err := reading.ReadLatest(s.Page, url)
			if err != nil {
				return err
			}
			if latest == nil || latest.ID == "" {
				return failf("No messages.")
			}
			msgID = latest.ID
		}
		if o.domMode {
			if err := messaging.UnreactDOM(ctx, s.Page, url, msgID, o.unreact); err != nil {
				return err
			}
		} else if err := messaging.Unreact(ctx, s.Page, channelID, msgID, o.unreact); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Unreacted %s from %s\n", o.unreact, msgID)
		return nil
	})
}
func (a *app) runEdit(ctx context.Context) error {
	o := a.opts
	url := actionURL(o)
	if url == "" {
		return failf("--edit requires a channel URL (use --url or --read)")
	}
	if o.text == "" {
		return failf("--edit requires --text")
	}
	if a.daemon != nil {
		if err := a.daemon.Edit(ctx, url, o.edit, o.text); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Edited %s\n", o.edit)
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		var msg *discord.Message
		var err error
		if o.domMode {
			msg, err = messaging.EditMessageDOM(ctx, s.Page, url, o.edit, o.text, messaging.SendMessageOptions{})
		} else {
			msg, err = messaging.EditMessage(ctx, s.Page, url, o.edit, o.text, messaging.EditMessageOptions{})
		}
		if err != nil {
			return err
		}
		if msg == nil {
			return failf("edit failed")
		}
		fmt.Fprintf(a.out, "Edited %s\n", o.edit)
		return nil
	})
}
func (a *app) runReply(ctx context.Context) error {
	o := a.opts
	url := actionURL(o)
	if url == "" {
		return failf("--reply requires a channel URL (use --url or --read)")
	}
	if o.text == "" {
		return failf("--reply requires --text")
	}
	if a.daemon != nil {
		if err := a.daemon.Reply(ctx, url, o.reply, o.text); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Replied to %s\n", o.reply)
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		var msg *discord.Message
		var err error
		if o.domMode {
			msg, err = messaging.ReplyDOM(ctx, s.Page, url, o.reply, o.text, messaging.SendMessageOptions{})
		} else {
			msg, err = messaging.ReplyTo(ctx, s.Page, url, o.reply, o.text)
		}
		if err != nil {
			return err
		}
		if msg == nil {
			return failf("reply failed")
		}
		fmt.Fprintf(a.out, "Replied to %s\n", o.reply)
		return nil
	})
}
func (a *app) printSlashReply(raw json.RawMessage) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return
	}
	var payload map[string]any
	if json.Unmarshal(raw, &payload) != nil {
		fmt.Fprintln(a.out, trimmed)
		return
	}
	if content, ok := payload["content"].(string); ok && content != "" {
		fmt.Fprintln(a.out, content)
		return
	}
	if text, ok := payload["text"].(string); ok && text != "" {
		fmt.Fprintln(a.out, text)
		return
	}
	fmt.Fprintln(a.out, trimmed)
}
func (a *app) runSlash(ctx context.Context) error {
	o := a.opts
	url := actionURL(o)
	if url == "" {
		return failf("--slash requires a channel URL (use --url or --read)")
	}
	args := splitArgs(o.args)
	if a.daemon != nil {
		raw, err := a.daemon.Slash(ctx, url, o.slash, args)
		if err != nil {
			return err
		}
		a.printSlashReply(raw)
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		reply, err := slash.SendSlash(s.Page, url, o.slash, args, slash.SendSlashOptions{})
		if err != nil {
			return err
		}
		if reply == nil {
			return failf("slash command returned no reply")
		}
		content := reply.Content
		if content == "" {
			content = reply.Text
		}
		if content != "" {
			fmt.Fprintln(a.out, content)
		}
		return nil
	})
}
func (a *app) runTyping(ctx context.Context) error {
	o := a.opts
	url := firstNonEmpty(o.typing, o.url)
	if url == "" {
		return failf("--typing requires a channel URL")
	}
	if a.daemon != nil {
		return a.daemon.Typing(ctx, url)
	}
	return a.directDoc(func(s *browser.Session) error {
		ok, err := messaging.SendTyping(ctx, s.Page, url)
		if err != nil {
			return err
		}
		if !ok {
			return failf("typing failed")
		}
		return nil
	})
}

// --- polls / pins ----------------------------------------------------------

// parsePollAnswer parses a --poll-answer SPEC: either "text" or "emoji|text".
func parsePollAnswer(spec string) (messaging.PollAnswerSpec, error) {
	emoji := ""
	text := spec
	if idx := strings.Index(spec, "|"); idx >= 0 {
		emoji = strings.TrimSpace(spec[:idx])
		text = spec[idx+1:]
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return messaging.PollAnswerSpec{}, fmt.Errorf("answer text is required in %q", spec)
	}
	return messaging.PollAnswerSpec{Text: text, Emoji: emoji}, nil
}

// parseAnswerIDs parses a comma-separated list of positive poll answer ids.
func parseAnswerIDs(s string) ([]int, error) {
	ids := make([]int, 0)
	for _, part := range strings.Split(s, ",") {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		n, err := strconv.Atoi(trimmed)
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("invalid answer id %q: must be a positive integer", trimmed)
		}
		ids = append(ids, n)
	}
	if len(ids) == 0 {
		return nil, errors.New("at least one answer id is required (use --answer-ids 1,2)")
	}
	return ids, nil
}
func pollChannelID(url string) (string, error) {
	channelID, ok := utils.ChannelIDOf(url)
	if !ok || channelID == "" {
		return "", failf("not a channel id or URL: %s", url)
	}
	return channelID, nil
}
func joinInts(ids []int) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.Itoa(id)
	}
	return strings.Join(parts, ",")
}
func printPollSpec(w io.Writer, spec messaging.PollSpec) {
	fmt.Fprintf(w, "question : %s\n", spec.Question)
	fmt.Fprintf(w, "multi    : %s\n", boolString(spec.AllowMultiselect))
	for i, ans := range spec.Answers {
		emoji := ""
		if ans.Emoji != "" {
			emoji = ans.Emoji + " "
		}
		fmt.Fprintf(w, "  [%d] %s%s\n", i+1, emoji, ans.Text)
	}
}

// printPollSummary prints a poll's question and answers, with vote counts,
// me_voted markers and finalized state when results are present.
func printPollSummary(w io.Writer, poll *discord.Poll) {
	if poll == nil {
		return
	}
	fmt.Fprintf(w, "question : %s\n", poll.Question.Text)
	fmt.Fprintf(w, "multi    : %s\n", boolString(poll.AllowMultiselect))
	if poll.Expiry != "" {
		fmt.Fprintf(w, "expires  : %s\n", poll.Expiry)
	}
	counts := make(map[int]discord.PollAnswerCount)
	if poll.Results != nil {
		for _, c := range poll.Results.AnswerCounts {
			counts[c.ID] = c
		}
	}
	for _, ans := range poll.Answers {
		emoji := ""
		if ans.PollMedia.Emoji != nil && ans.PollMedia.Emoji.Name != "" {
			emoji = ans.PollMedia.Emoji.Name + " "
		}
		if poll.Results != nil {
			c := counts[ans.AnswerID]
			me := ""
			if c.MeVoted {
				me = " (me voted)"
			}
			fmt.Fprintf(w, "  [%d] %s%s: %d vote(s)%s\n", ans.AnswerID, emoji, ans.PollMedia.Text, c.Count, me)
		} else {
			fmt.Fprintf(w, "  [%d] %s%s\n", ans.AnswerID, emoji, ans.PollMedia.Text)
		}
	}
	if poll.Results != nil {
		fmt.Fprintf(w, "finalized: %s\n", boolString(poll.Results.IsFinalized))
	}
}
func (a *app) runPoll(ctx context.Context) error {
	o := a.opts
	url := actionURL(o)
	if url == "" {
		return failf("--poll requires a channel URL (use --url or --read)")
	}
	question := strings.TrimSpace(o.poll)
	if question == "" {
		return failf("--poll requires a question")
	}
	answers := make([]messaging.PollAnswerSpec, 0, len(o.pollAnswers))
	for _, raw := range o.pollAnswers {
		ans, err := parsePollAnswer(raw)
		if err != nil {
			return failf("--poll-answer: %v", err)
		}
		answers = append(answers, ans)
	}
	if len(answers) == 0 {
		return failf("--poll requires at least one --poll-answer")
	}
	spec := messaging.PollSpec{
		Content:          o.text,
		Question:         question,
		Answers:          answers,
		DurationHours:    o.pollDuration,
		AllowMultiselect: o.pollMultiselect,
	}
	printCreated := func(msg *discord.Message) {
		fmt.Fprintf(a.out, "Created poll %s\n", msg.ID)
		if msg.Poll != nil {
			printPollSummary(a.out, msg.Poll)
		} else {
			printPollSpec(a.out, spec)
		}
	}
	if a.daemon != nil {
		msg, err := a.daemon.CreatePoll(ctx, url, spec)
		if err != nil {
			return err
		}
		if msg == nil {
			return failf("poll create failed")
		}
		printCreated(&discord.Message{ID: msg.ID, Poll: msg.Poll})
		return nil
	}
	if a.daemon == nil && o.domMode && strings.TrimSpace(spec.Content) != "" {
		return failf("poll caption/content is not supported in dom-mode; omit content or disable dom-mode")
	}
	return a.directDoc(func(s *browser.Session) error {
		var msg *discord.Message
		var err error
		if o.domMode {
			msg, err = messaging.CreatePollUI(ctx, s.Page, url, spec, messaging.PollOptions{})
		} else {
			msg, err = messaging.CreatePoll(ctx, s.Page, url, spec, messaging.PollOptions{})
		}
		if err != nil {
			return err
		}
		printCreated(msg)
		return nil
	})
}
func (a *app) runVotePoll(ctx context.Context) error {
	o := a.opts
	url := actionURL(o)
	if url == "" {
		return failf("--vote-poll requires a channel URL (use --url or --read)")
	}
	msgID := strings.TrimSpace(o.votePoll)
	if msgID == "" {
		return failf("--vote-poll requires a message id")
	}
	ids, err := parseAnswerIDs(o.answerIDs)
	if err != nil {
		return failf("--vote-poll: %v", err)
	}
	if a.daemon != nil {
		if err := a.daemon.VotePoll(ctx, url, msgID, ids); err != nil {
			return err
		}
	} else {
		channelID := ""
		if !o.domMode {
			var err error
			channelID, err = pollChannelID(url)
			if err != nil {
				return err
			}
		}
		if err := a.directDoc(func(s *browser.Session) error {
			if o.domMode {
				return messaging.VotePollDOM(ctx, s.Page, url, msgID, ids)
			}
			return messaging.VotePoll(ctx, s.Page, channelID, msgID, ids)
		}); err != nil {
			return err
		}
	}
	fmt.Fprintf(a.out, "Voted on poll %s: answers %s\n", msgID, joinInts(ids))
	return nil
}
func (a *app) runPollResults(ctx context.Context) error {
	o := a.opts
	url := actionURL(o)
	if url == "" {
		return failf("--poll-results requires a channel URL (use --url or --read)")
	}
	msgID := strings.TrimSpace(o.pollResults)
	if msgID == "" {
		return failf("--poll-results requires a message id")
	}
	var poll *discord.Poll
	if a.daemon != nil {
		var err error
		poll, err = a.daemon.PollResults(ctx, url, msgID)
		if err != nil {
			return err
		}
	} else {
		channelID, err := pollChannelID(url)
		if err != nil {
			return err
		}
		if err := a.directDoc(func(s *browser.Session) error {
			p, err := messaging.PollResults(ctx, s.Page, channelID, msgID)
			if err != nil {
				return err
			}
			poll = p
			return nil
		}); err != nil {
			return err
		}
	}
	if poll == nil {
		return failf("poll results unavailable")
	}
	fmt.Fprintf(a.out, "Poll %s\n", msgID)
	printPollSummary(a.out, poll)
	return nil
}
func isSnowflake(s string) bool {
	if len(s) < 17 || len(s) > 20 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

type pinRow struct {
	id      string
	author  string
	content string
}

var pinSanitizer = strings.NewReplacer("\t", " ", "\r", " ", "\n", " ")

func printPins(w io.Writer, rows []pinRow) {
	if len(rows) == 0 {
		fmt.Fprintln(w, "No pinned messages.")
		return
	}
	for i := range rows {
		fmt.Fprintf(w, "%s\t%s\t%s\n", rows[i].id, rows[i].author, pinSanitizer.Replace(rows[i].content))
	}
}

func (a *app) runPollVoters(ctx context.Context) error {
	o := a.opts
	url := actionURL(o)
	if url == "" {
		return failf("--poll-voters requires a channel URL (use --url or --read)")
	}
	msgID := strings.TrimSpace(o.pollVoters)
	if !isSnowflake(msgID) {
		return failf("--poll-voters requires a valid message snowflake id")
	}
	ids, err := parseAnswerIDs(o.answerIDs)
	if err != nil {
		return failf("--answer-ids: %v", err)
	}
	if len(ids) != 1 {
		return failf("--poll-voters requires a single integer --answer-ids")
	}
	var users []messaging.PollVoter
	if a.daemon != nil {
		users, err = a.daemon.PollVoters(ctx, url, msgID, ids[0])
		if err != nil {
			return err
		}
	} else {
		channelID, err := pollChannelID(url)
		if err != nil {
			return err
		}
		if err := a.directDoc(func(s *browser.Session) error {
			u, err := messaging.PollVoters(ctx, s.Page, channelID, msgID, ids[0])
			if err != nil {
				return err
			}
			users = u
			return nil
		}); err != nil {
			return err
		}
	}
	if len(users) == 0 {
		fmt.Fprintln(a.out, "No voters.")
		return nil
	}
	for _, u := range users {
		fmt.Fprintf(a.out, "%s\t%s\t%s\n", u.ID, u.Username, u.GlobalName)
	}
	return nil
}
func (a *app) runListPins(ctx context.Context) error {
	o := a.opts
	url := actionURL(o)
	if url == "" {
		return failf("--pins requires a channel URL (use --url or --read)")
	}
	var rows []pinRow
	if a.daemon != nil {
		pins, err := a.daemon.ListPins(ctx, url)
		if err != nil {
			return err
		}
		rows = make([]pinRow, len(pins))
		for i := range pins {
			rows[i] = pinRow{id: pins[i].ID, author: pins[i].Author, content: pins[i].Content}
		}
	} else {
		channelID, err := pollChannelID(url)
		if err != nil {
			return err
		}
		if err := a.directDoc(func(s *browser.Session) error {
			pins, err := messaging.ListPins(ctx, s.Page, channelID)
			if err != nil {
				return err
			}
			rows = make([]pinRow, len(pins))
			for i := range pins {
				rows[i] = pinRow{id: pins[i].ID, author: pins[i].Author, content: pins[i].Content}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	printPins(a.out, rows)
	return nil
}
func (a *app) runPinAction(ctx context.Context, action, rawID string) error {
	o := a.opts
	url := actionURL(o)
	if url == "" {
		return failf("--%s requires a channel URL (use --url or --read)", action)
	}
	msgID := strings.TrimSpace(rawID)
	if msgID == "" {
		return failf("--%s requires a message id", action)
	}
	if a.daemon != nil {
		if err := a.daemon.Pin(ctx, url, msgID, action); err != nil {
			return err
		}
	} else {
		channelID := ""
		if !o.domMode {
			var err error
			channelID, err = pollChannelID(url)
			if err != nil {
				return err
			}
		}
		if err := a.directDoc(func(s *browser.Session) error {
			if o.domMode {
				if action == "pin" {
					return messaging.PinMessageDOM(ctx, s.Page, url, msgID)
				}
				return messaging.UnpinMessageDOM(ctx, s.Page, url, msgID)
			}
			if action == "pin" {
				return messaging.PinMessage(ctx, s.Page, channelID, msgID)
			}
			return messaging.UnpinMessage(ctx, s.Page, channelID, msgID)
		}); err != nil {
			return err
		}
	}
	if action == "pin" {
		fmt.Fprintf(a.out, "Pinned %s\n", msgID)
	} else {
		fmt.Fprintf(a.out, "Unpinned %s\n", msgID)
	}
	return nil
}
func (a *app) runPin(ctx context.Context) error {
	return a.runPinAction(ctx, "pin", a.opts.pin)
}
func (a *app) runUnpin(ctx context.Context) error {
	return a.runPinAction(ctx, "unpin", a.opts.unpin)
}
func (a *app) runDM(ctx context.Context) error {
	o := a.opts
	userID := strings.TrimSpace(o.dm)
	if userID == "" {
		return failf("--dm requires USERID")
	}
	if o.text == "" {
		return failf("--dm requires --text")
	}
	printSentDM := func(msg *daemonMessage) {
		fmt.Fprintf(a.out, "Sent DM %s as %s: %s\n", msg.ID, msg.Author, reprString(msg.Content))
	}
	if a.daemon != nil {
		msg, err := a.daemon.SendDM(ctx, userID, o.text)
		if err != nil {
			return err
		}
		if msg == nil {
			return failf("Could not place the text in the composer; nothing was sent.")
		}
		printSentDM(msg)
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		msg, err := messaging.SendDM(ctx, s.Page, userID, o.text, messaging.SendMessageOptions{})
		if err != nil {
			return err
		}
		if msg == nil {
			return failf("Could not place the text in the composer; nothing was sent.")
		}
		fmt.Fprintf(a.out, "Sent DM %s as %s: %s\n", msg.ID, msg.Author, reprString(msg.Content))
		return nil
	})
}
func printThreads(w io.Writer, threads []discord.Thread) {
	for _, th := range threads {
		fmt.Fprintf(w, "%s  %s\n", th.ID, th.Name)
	}
}
func (a *app) runThreadCreate(ctx context.Context) error {
	o := a.opts
	name := strings.TrimSpace(o.threadCreate)
	if name == "" {
		return failf("--thread-create requires NAME")
	}
	url := firstNonEmpty(o.url)
	if url == "" {
		return failf("--thread-create requires --url CHANNEL")
	}
	if a.daemon != nil {
		if o.threadFrom != "" {
			threadID, err := a.daemon.CreateThreadFrom(ctx, url, o.threadFrom, name)
			if err != nil {
				return err
			}
			if threadID == "" {
				return failf("thread was not created")
			}
			fmt.Fprintf(a.out, "Created thread %s: %s\n", threadID, name)
			return nil
		}
		thread, channelID, err := a.daemon.CreateThread(ctx, url, name, 0)
		if err != nil {
			return err
		}
		if thread == nil {
			return failf("thread was not created")
		}
		fmt.Fprintf(a.out, "Created thread %s in %s: %s\n", thread.ID, channelID, thread.Name)
		return nil
	}
	if o.domMode && o.threadFrom == "" {
		return failf("thread creation in dom-mode requires a source message; use --thread-from MSGID with --thread-create")
	}
	return a.directDoc(func(s *browser.Session) error {
		if o.domMode {
			threadID, err := messaging.CreateThreadUI(ctx, s.Page, url, o.threadFrom, name)
			if err != nil {
				return err
			}
			if threadID == "" {
				return failf("thread was not created")
			}
			fmt.Fprintf(a.out, "Created thread %s in %s: %s\n", threadID, url, name)
			return nil
		}
		// REST fallback ignores o.threadFrom, matching
		// camodisc.Client.CreateThreadFrom.
		thread, channelID, err := messaging.CreateThreadIn(ctx, s.Page, url, name)
		if err != nil {
			return err
		}
		if thread == nil {
			return failf("thread was not created")
		}
		fmt.Fprintf(a.out, "Created thread %s in %s: %s\n", thread.ID, channelID, thread.Name)
		return nil
	})
}
func (a *app) runThreads(ctx context.Context) error {
	o := a.opts
	url := firstNonEmpty(o.url)
	if url == "" {
		return failf("--threads requires --url CHANNEL")
	}
	if a.daemon != nil {
		threads, err := a.daemon.ListThreads(ctx, url)
		if err != nil {
			return err
		}
		printThreads(a.out, threads)
		fmt.Fprintf(a.errOut, "\n%d thread(s)\n", len(threads))
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		channelID, err := pollChannelID(url)
		if err != nil {
			return err
		}
		client := &discord.Client{Token: browser.LocalToken(s.Page)}
		threads, err := client.ListActiveThreads(ctx, channelID)
		if err != nil {
			return err
		}
		printThreads(a.out, threads)
		fmt.Fprintf(a.errOut, "\n%d thread(s)\n", len(threads))
		return nil
	})
}
func (a *app) runThreadJoin(ctx context.Context) error {
	threadID := strings.TrimSpace(a.opts.threadJoin)
	if threadID == "" {
		return failf("--thread-join requires ID")
	}
	if a.daemon != nil {
		if err := a.daemon.JoinThread(ctx, threadID); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Joined thread %s\n", threadID)
		return nil
	}
	return a.directDoc(func(s *browser.Session) error {
		client := &discord.Client{Token: browser.LocalToken(s.Page)}
		if err := client.JoinThread(ctx, threadID); err != nil {
			return err
		}
		fmt.Fprintf(a.out, "Joined thread %s\n", threadID)
		return nil
	})
}
