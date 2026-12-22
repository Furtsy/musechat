package tui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	demoWordDelay = 45 * time.Millisecond
	demoAccount   = "Demo account"
)

type demoChat struct {
	info ChatInfo
	msgs []Message
}

// demoBackend is an in-memory Backend with scripted sample content. It never
// touches the network, the state file or the account store.
type demoBackend struct {
	mu      sync.Mutex
	chats   []*demoChat
	cur     int
	replies int
	delay   time.Duration
	created int
}

// NewDemoBackend returns the sample backend; times are relative to base.
func NewDemoBackend(base time.Time) Backend {
	ago := func(d time.Duration) time.Time { return base.Add(-d) }
	mn, hour, day := time.Minute, time.Hour, 24*time.Hour
	chat := func(id, title string, age time.Duration, msgs ...Message) *demoChat {
		return &demoChat{info: ChatInfo{ID: id, Title: title, Updated: ago(age)}, msgs: msgs}
	}
	user := func(age time.Duration, text string) Message {
		return Message{Role: RoleUser, Text: text, At: ago(age)}
	}
	muse := func(age time.Duration, text string) Message {
		return Message{Role: RoleMuse, Text: text, At: ago(age)}
	}
	return &demoBackend{
		delay: demoWordDelay,
		chats: []*demoChat{
			chat("demo-main", "Main chat", 4*mn,
				muse(46*mn, demoPoster),
				muse(21*mn, demoUpdate),
				user(5*mn, "Can you plan my week?"),
				muse(4*mn, demoWeek)),
			chat("demo-lisbon", "Trip to Lisbon", 2*hour,
				user(2*hour+9*mn, "Three days in Lisbon in May. What should I not miss?"),
				muse(2*hour, demoLisbon)),
			chat("demo-sourdough", "Sourdough lab", 1*day,
				user(day+10*mn, "My starter smells like nail polish."),
				muse(day, demoSourdough)),
			chat("demo-q4", "Q4 launch plan", 3*day,
				muse(3*day, demoLaunch)),
			chat("demo-reading", "Reading list", 6*day,
				user(6*day+3*mn, "Short novels for a long flight?"),
				muse(6*day, demoReading)),
			chat("demo-gifts", "Gift ideas", 15*day,
				muse(15*day, "Tell me about the person and your budget, and I will suggest a few ideas.")),
		},
	}
}

func (b *demoBackend) AccountLabel() string { return demoAccount }

func (b *demoBackend) Current() ChatInfo {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.chats[b.cur].info
}

func (b *demoBackend) Chats() ([]ChatInfo, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]ChatInfo, len(b.chats))
	for i, c := range b.chats {
		out[i] = c.info
	}
	return out, nil
}

func (b *demoBackend) Open(target string) (ChatInfo, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if n, err := strconv.Atoi(target); err == nil && n > 0 && n <= len(b.chats) {
		b.cur = n - 1
		return b.chats[b.cur].info, nil
	}
	for i, c := range b.chats {
		if c.info.ID == target {
			b.cur = i
			return c.info, nil
		}
	}
	return ChatInfo{}, fmt.Errorf("no chat found for %q", target)
}

func (b *demoBackend) History() ([]Message, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]Message(nil), b.chats[b.cur].msgs...), nil
}

func (b *demoBackend) NewChat() ChatInfo {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.created++
	c := &demoChat{info: ChatInfo{ID: "demo-new-" + strconv.Itoa(b.created), Title: "New chat", Updated: time.Now()}}
	b.chats = append([]*demoChat{c}, b.chats...)
	b.cur = 0
	return c.info
}

// Send streams a canned reply word by word.
func (b *demoBackend) Send(ctx context.Context, text string, onPartial func(string)) (string, error) {
	b.mu.Lock()
	chat := b.chats[b.cur]
	chat.msgs = append(chat.msgs, Message{Role: RoleUser, Text: text, At: time.Now()})
	if chat.info.Title == "New chat" {
		chat.info.Title = firstLine(text, 40)
	}
	reply := demoReply(b.replies, text)
	b.replies++
	b.mu.Unlock()

	var acc strings.Builder
	for i, word := range strings.SplitAfter(reply, " ") {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(b.delay):
		}
		acc.WriteString(word)
		if i%2 == 1 {
			onPartial(acc.String())
		}
	}
	b.mu.Lock()
	chat.msgs = append(chat.msgs, Message{Role: RoleMuse, Text: reply, At: time.Now()})
	chat.info.Updated = time.Now()
	b.mu.Unlock()
	return reply, nil
}

func (b *demoBackend) Command(name string, args []string) Outcome {
	switch name {
	case "status":
		return Outcome{Lines: []string{"demo mode", "sample data, nothing is sent to Muse"}}
	case "rename", "pin", "unpin", "archive", "unarchive", "delete", "search":
		return Outcome{Err: errors.New("chat management is not available in demo mode")}
	}
	return Outcome{Lines: []string{"Accounts are not available in demo mode."}}
}

func demoReply(n int, text string) string {
	replies := []string{
		"Happy to help with that. Here is a quick take on \"" + firstLine(text, 48) + "\":\n\n" +
			"- **Start small**: pick the one step you can finish today.\n" +
			"- **Write it down**: a short list beats a perfect plan.\n" +
			"- **Check back**: I can remind you tomorrow morning.",
		"Good question. A simple way to look at it:\n\n" +
			"1. Name the goal in one sentence.\n2. List what you already have.\n3. Decide the next smallest step.\n\n" +
			"> This is a scripted demo reply. Nothing you type here leaves your terminal.",
		"Here is a tiny sketch you can adapt:\n\n```text\nidea -> outline -> draft -> review\n```\n\n" +
			"Say the word and I will fill in each step with `real` details.",
	}
	return replies[n%len(replies)]
}

const demoPoster = "Here is a first draft for the **Open Studio** poster:\n\n" +
	"- Thursday, 7 PM at the Harbor Loft\n" +
	"- Live demos, snacks and a small raffle\n" +
	"- Free entry, bring a friend\n\n" +
	"Preview it here: [poster draft](https://example.com/poster-draft)"

const demoUpdate = "**Update**: your dentist reminder is set for *Friday, 8:30 AM*. " +
	"I also added a note to bring your insurance card."

const demoWeek = "## Your week, at a glance\n\n" +
	"- **Mon**: focus block for the Q4 launch plan\n" +
	"- **Tue**: poster review, then lunch with Sam\n" +
	"- **Thu**: Open Studio Night, doors at 7 PM\n" +
	"- **Fri**: dentist at 8:30 AM, light admin after\n\n" +
	"> Wednesday stays free for deep work."

const demoLisbon = "Three days goes a long way in Lisbon:\n\n" +
	"1. **Day 1**: Alfama on foot, then the sunset at Miradouro da Senhora do Monte\n" +
	"2. **Day 2**: Belem for the tower and pasteis, an afternoon at LX Factory\n" +
	"3. **Day 3**: day trip to Sintra, back for dinner in Bairro Alto\n\n" +
	"Tip: take tram 28 early, before the queues."

const demoSourdough = "A sharp, acetone smell usually means the starter is **hungry**.\n\n" +
	"- Feed it more often for a few days\n" +
	"- Keep it warm, around 24 C\n" +
	"- Use a 1:5:5 ratio:\n\n" +
	"```text\nstarter 20 g\nflour   100 g\nwater   100 g\n```"

const demoLaunch = "## Q4 launch plan\n\n" +
	"- [ ] Lock the scope by *Oct 14*\n" +
	"- [ ] Poster and landing page draft\n" +
	"- [ ] Dry run with the support team\n\n" +
	"I can turn this into a day-by-day schedule whenever you like."

const demoReading = "Short novels that fit a long flight:\n\n" +
	"- *The Old Man and the Sea*\n" +
	"- *Of Mice and Men*\n" +
	"- *Breakfast at Tiffany's*\n\n" +
	"Want something lighter, or more mysterious?"

// ExportChat is the demo's stand-in for a real export; it writes nothing.
func (b *demoBackend) ExportChat() (string, error) {
	return "muse-export/demo-main.md", nil
}
