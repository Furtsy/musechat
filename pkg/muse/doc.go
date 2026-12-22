// Package muse is a Go client for the Muse chat app (muse.ai), built on the
// same code as the musechat command-line tool.
//
// It is unofficial: it uses an undocumented protocol that can change without
// notice, and automating a Muse account may violate Meta's terms. Use it at
// your own risk.
//
// A Client needs a signed-in session. Sign in once with `musechat login`, then
// load the saved session with WithStateDir (or no option for the default
// location), or pass a hatch_sess cookie with WithCookie.
//
//	c, err := muse.New(muse.WithStateDir("/path/to/state"))
//	if err != nil {
//		log.Fatal(err)
//	}
//	defer c.Close()
//	reply, err := c.Ask(ctx, "Summarize my notes")
//
// A Client holds no global state, is safe for concurrent use (calls run one at
// a time over a single encrypted connection) and never writes the session file.
// Errors can be tested with errors.Is against ErrNotLoggedIn,
// ErrSessionExpired, ErrTimeout and ErrClosed.
//
// Every call honors its context. Close cancels calls in progress, which then
// return ErrClosed, so it does not wait for a reply or the Ask timeout.
// OnDelta callbacks run on their own goroutine, outside the Client's lock, and
// must not call methods of the Client. WithCookie takes a bare hatch_sess value
// or a Cookie header; text is read as a header only when it contains
// "hatch_sess=" or ";".
package muse
