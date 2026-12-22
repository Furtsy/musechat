package cli

import (
	"context"

	"github.com/Furtsy/musechat/internal/chat"
	"github.com/Furtsy/musechat/internal/openaiserver"
	"github.com/Furtsy/musechat/internal/state"
)

func configCommand(rest []string) error {
	return configCommandWith(rest, flags{})
}

// showConfig prints the effective settings: the file's values, or the built-in
// default for every key it leaves out.
func showConfig() error {
	return showConfigWith(flags{})
}

func buildReport(online bool) doctorReport {
	return buildReportWithProxy(online, "")
}

// authenticatedCheck reports whether the saved session still authenticates
// against Muse using the default transport (environment proxy only).
func authenticatedCheck(probe sessionProbe) check {
	return authenticatedCheckWithProxy(probe, "")
}

// probeMuseSession uses the session-level check from the login flow with the
// saved cookies and access token. It is a single lightweight request, so it
// does not wake the Muse VM. httpx only sends credentials to Muse origins.
func probeMuseSession(ctx context.Context, st state.State) (string, error) {
	return probeMuseSessionWithProxy(ctx, st, "")
}

// runPlainREPL reads prompts line by line when stdin or stdout is not a terminal.
func runPlainREPL(st *state.State, service *chat.Service, p painter) error {
	return runPlainREPLWith(st, service, p, true)
}

func searchCommand(f flags, rest []string, p painter) error {
	return searchCommandWithLog(f, rest, p, func(string, string) {})
}

func newPoolAsker(members []*poolMember) *poolAsker {
	return newPoolAskerWithQueue(members, openaiserver.DefaultQueueWait)
}
