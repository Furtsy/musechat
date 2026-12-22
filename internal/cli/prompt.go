package cli

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"golang.org/x/term"
)

var stdinReader = bufio.NewReader(os.Stdin)

func askLine(question string) (string, error) {
	_, _ = fmt.Fprint(os.Stderr, question)
	line, err := stdinReader.ReadString('\n')
	if err != nil && len(line) == 0 {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func askSecret(question string) (string, error) {
	if !isTTY(os.Stdin) {
		return askLine(question)
	}
	_, _ = fmt.Fprint(os.Stderr, question)
	value, err := term.ReadPassword(int(os.Stdin.Fd()))
	_, _ = fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(value)), nil
}
