# Use from Go

`github.com/Furtsy/musechat/pkg/muse` is a small public SDK over the same code.
Sign in once with `musechat login`, then:

```go
c, err := muse.New(muse.WithStateDir(stateDir)) // or muse.WithCookie(...)
if err != nil {
	log.Fatal(err) // errors.Is(err, muse.ErrNotLoggedIn)
}
defer c.Close()
reply, err := c.Ask(ctx, "Summarize my notes", muse.NewChat())
if errors.Is(err, muse.ErrTimeout) { /* retry later */ }
fmt.Println(reply.Text)
chats, err := c.Chats(ctx) // []muse.Chat
if err == nil && len(chats) > 0 {
	history, _ := c.History(ctx, chats[0].ID) // []muse.Message
	_ = history
}
```

`Ask` also takes `muse.InSession(id)`, `muse.NewChat()` and
`muse.OnDelta(func(string))`. Options for `New`: `WithCookie`, `WithStateDir`,
`WithHTTPClient`, `WithTimeout`, `WithLogger`. Errors match `ErrNotLoggedIn`,
`ErrSessionExpired`, `ErrTimeout`, `ErrClosed` and `ErrConflictingOptions` with
`errors.Is`; a failed HTTP call also unwraps to `*muse.APIError` (`errors.As`).
The client never writes your session file. The SDK is pre-1.0: pin a version and
expect minor API changes before 1.0. See
[pkg.go.dev](https://pkg.go.dev/github.com/Furtsy/musechat/pkg/muse) for details.
