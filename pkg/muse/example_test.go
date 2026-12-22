package muse_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/Furtsy/musechat/pkg/muse"
)

// Examples that call Ask, Chats or History are compiled but not run: they need
// a signed-in Muse account. Examples without an Output comment are skipped by
// go test; examples with one run offline and print deterministic output.

func ExampleNew() {
	c, err := muse.New(muse.WithStateDir("/path/to/state"), muse.WithTimeout(2*time.Minute))
	if errors.Is(err, muse.ErrNotLoggedIn) {
		log.Fatal("run `musechat login` first")
	}
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = c.Close() }()
}

func ExampleWithCookie() {
	c, err := muse.New(
		muse.WithCookie("hatch_sess=example"),
		muse.WithTimeout(2*time.Minute),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = c.Close() }()

	// New validates the cookie but does not touch the network; the connection
	// opens on the first Ask, Chats or History call.
	fmt.Println("client ready")
	// Output: client ready
}

func ExampleErrNotLoggedIn() {
	dir, err := os.MkdirTemp("", "muse-example")
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	_, err = muse.New(muse.WithStateDir(dir))
	if errors.Is(err, muse.ErrNotLoggedIn) {
		fmt.Println("not logged in")
	}
	// Output: not logged in
}

func ExampleClient_Ask() {
	c, err := muse.New() // uses the default musechat state directory
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = c.Close() }()

	reply, err := c.Ask(context.Background(), "Explain Go interfaces in one line", muse.NewChat())
	if errors.Is(err, muse.ErrTimeout) {
		log.Fatal("Muse is slow today")
	}
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(reply.Text)
}

func ExampleClient_Chats() {
	c, err := muse.New()
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = c.Close() }()

	chats, err := c.Chats(context.Background())
	if err != nil {
		log.Fatal(err)
	}
	for _, chat := range chats {
		fmt.Println(chat.ID, chat.Title)
	}
}

func ExampleClient_History() {
	c, err := muse.New()
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = c.Close() }()

	messages, err := c.History(context.Background(), "session-id")
	if err != nil {
		log.Fatal(err)
	}
	for _, m := range messages {
		fmt.Printf("%s: %s\n", m.Role, m.Text)
	}
}

func ExampleOnDelta() {
	c, err := muse.New()
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = c.Close() }()

	reply, err := c.Ask(context.Background(), "Write a haiku about Go",
		muse.NewChat(),
		muse.OnDelta(func(piece string) {
			fmt.Print(piece) // print each piece as it arrives
		}))
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("\n%d characters\n", len(reply.Text))
}

func ExampleInSession() {
	c, err := muse.New()
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = c.Close() }()

	first, err := c.Ask(context.Background(), "My favourite colour is blue", muse.NewChat())
	if err != nil {
		log.Fatal(err)
	}
	reply, err := c.Ask(context.Background(), "What is my favourite colour?",
		muse.InSession(first.SessionID))
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(reply.Text)
}

func ExampleNewChat() {
	c, err := muse.New()
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = c.Close() }()

	reply, err := c.Ask(context.Background(), "Start a fresh topic", muse.NewChat())
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(reply.Text)
}
