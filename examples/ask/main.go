// Command ask sends one prompt to Muse through the musechat Go SDK and prints
// the reply. Sign in once with `musechat login` first.
//
//	go run ./examples/ask "Summarize the Noise XX handshake in 3 bullets"
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/Furtsy/musechat/pkg/muse"
)

func main() {
	if len(os.Args) < 2 {
		log.Fatal("usage: ask <prompt>")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	client, err := muse.New()
	if errors.Is(err, muse.ErrNotLoggedIn) {
		log.Fatal("not signed in: run `musechat login` first")
	}
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	reply, err := client.Ask(ctx, strings.Join(os.Args[1:], " "), muse.NewChat())
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(reply.Text)
}
