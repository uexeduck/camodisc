package camodisc

import (
	"github.com/uexeduck/camodisc/internal/browser"
	"github.com/uexeduck/camodisc/internal/discord"
	"github.com/uexeduck/camodisc/internal/messaging"
)

// Message is a Discord message as returned by the DOM readers and REST API.
type Message = discord.Message

// Attachment is a file attached to a message.
type Attachment = discord.Attachment

// Embed is a message embed.
type Embed = discord.Embed

// EmbedField is one field inside an embed.
type EmbedField = discord.EmbedField

// Reaction is an emoji reaction summary on a message.
type Reaction = discord.Reaction

// Sticker is a sticker referenced by a message.
type Sticker = discord.Sticker

// Poll is a Discord poll attached to a message.
type Poll = discord.Poll

// PollQuestion is the question text of a poll.
type PollQuestion = discord.PollQuestion

// PollAnswer is one answer definition of a poll.
type PollAnswer = discord.PollAnswer

// PollMedia is the text/emoji media of a poll question or answer.
type PollMedia = discord.PollMedia

// PollAnswerCount is a single answer's vote count in poll results.
type PollAnswerCount = discord.PollAnswerCount

// PollResults is the current tally of a poll.
type PollResults = discord.PollResults

// PollSpec describes a poll to create with Client.CreatePoll.
type PollSpec = messaging.PollSpec

// PollAnswerSpec is one answer in a PollSpec.
type PollAnswerSpec = messaging.PollAnswerSpec

// User is the logged-in Discord account returned by Client.WhoAmI.
type User = discord.CurrentUser

// Guild is a Discord server the logged-in account belongs to.
type Guild = discord.Guild

// Channel is a guild channel returned by Client.Channels.
type Channel = discord.Channel

// Thread is a Discord thread channel.
type Thread = discord.Thread

// Profile selects a browser launch preset.
type Profile = browser.Profile

const (
	// ProfileInteractive loads images and media normally. It is the default.
	ProfileInteractive Profile = browser.ProfileInteractive
	// ProfileBot blocks images, intended for headless bot sessions.
	ProfileBot Profile = browser.ProfileBot
)
