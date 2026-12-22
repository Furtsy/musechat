package agent

import (
	"math/rand"
	"strings"
	"testing"
)

func block(body string) string { return "```muse-action\n" + body + "\n```" }

func TestParseActionValid(t *testing.T) {
	cases := []struct {
		name, reply string
		check       func(Action) bool
		prose       string
	}{
		{"read", "Let me look.\n" + block(`{"tool":"read_file","path":"a.go"}`), func(a Action) bool { return a.Tool == ToolRead && a.Path == "a.go" }, "Let me look."},
		{"list", block(`{"tool":"list_dir","path":"."}`), func(a Action) bool { return a.Tool == ToolList }, ""},
		{"list no path", block(`{"tool":"list_dir"}`), func(a Action) bool { return a.Path == "" }, ""},
		{"search", block(`{"tool":"search","pattern":"func \\w+","path":"."}`), func(a Action) bool { return a.Pattern == `func \w+` }, ""},
		{"write empty content", block(`{"tool":"write_file","path":"x","content":""}`), func(a Action) bool { return a.hasContent }, ""},
		{"replace empty new", block(`{"tool":"replace","path":"x","old":"a","new":""}`), func(a Action) bool { return a.hasNew && a.Old == "a" }, ""},
		{"run", "before\n" + block(`{"tool":"run","command":"go test ./..."}`) + "\nafter", func(a Action) bool { return a.Command == "go test ./..." }, "before\nafter"},
		{"done", block(`{"tool":"done","summary":"ok"}`), func(a Action) bool { return a.Summary == "ok" }, ""},
		{"crlf", strings.ReplaceAll(block(`{"tool":"done","summary":"x"}`), "\n", "\r\n"), func(a Action) bool { return a.Tool == ToolDone }, ""},
		{"indented fence and upper tag", "  ```Muse-Action  \n{\"tool\":\"done\",\"summary\":\"x\"}\n  ```", func(a Action) bool { return a.Tool == ToolDone }, ""},
		{"pretty json", block("{\n  \"tool\": \"read_file\",\n  \"path\": \"a.go\"\n}"), func(a Action) bool { return a.Path == "a.go" }, ""},
		{"other fenced code kept as prose", "```go\nx := 1\n```\n" + block(`{"tool":"done","summary":"s"}`), func(a Action) bool { return a.Tool == ToolDone }, "```go\nx := 1\n```"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			act, prose, err := ParseAction(tc.reply)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !tc.check(act) {
				t.Fatalf("wrong action: %+v", act)
			}
			if prose != tc.prose {
				t.Fatalf("prose = %q, want %q", prose, tc.prose)
			}
		})
	}
}

func TestParseActionRejects(t *testing.T) {
	cases := map[string]string{
		"no block":       "I will read the file now.",
		"wrong tag":      "```json\n{\"tool\":\"done\",\"summary\":\"x\"}\n```",
		"two blocks":     block(`{"tool":"done","summary":"a"}`) + "\n" + block(`{"tool":"done","summary":"b"}`),
		"invalid json":   block(`{"tool":"read_file","path":`),
		"trailing comma": block(`{"tool":"read_file","path":"a",}`),
		"two objects":    block(`{"tool":"done","summary":"a"}{"tool":"done","summary":"b"}`),
		"trailing text":  block(`{"tool":"done","summary":"a"} extra`),
		"array":          block(`[{"tool":"done"}]`),
		"unknown tool":   block(`{"tool":"rm","path":"a"}`),
		"unknown field":  block(`{"tool":"read_file","path":"a","sudo":true}`),
		"wrong field":    block(`{"tool":"read_file","path":"a","command":"ls"}`),
		"read no path":   block(`{"tool":"read_file"}`),
		"search no pat":  block(`{"tool":"search"}`),
		"write no body":  block(`{"tool":"write_file","path":"a"}`),
		"replace no old": block(`{"tool":"replace","path":"a","old":"","new":"b"}`),
		"replace no new": block(`{"tool":"replace","path":"a","old":"x"}`),
		"run blank":      block(`{"tool":"run","command":"  "}`),
		"unclosed":       "```muse-action\n{\"tool\":\"done\"}",
		"number as path": block(`{"tool":"read_file","path":5}`),
		"huge pattern":   block(`{"tool":"search","pattern":"` + strings.Repeat("a", 600) + `"}`),
		"empty":          "",
		"only fence":     "```muse-action\n```",
		"null":           block(`null`),
	}
	for name, reply := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, err := ParseAction(reply); err == nil {
				t.Fatalf("expected an error for %q", reply)
			}
		})
	}
}

func FuzzParseAction(f *testing.F) {
	f.Add(block(`{"tool":"read_file","path":"a"}`))
	f.Add("```muse-action\n{")
	f.Add("```muse-action\n```\n```muse-action")
	f.Fuzz(func(t *testing.T, reply string) {
		_, _, _ = ParseAction(reply)
	})
}

// TestParseActionNeverPanics throws random and mutated text at the parser.
func TestParseActionNeverPanics(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	seed := block(`{"tool":"replace","path":"a.go","old":"x","new":"y"}`)
	pieces := []string{"```", "```muse-action", "\n", "{", "}", `"tool"`, `:`, `"`, `\`, "\x00", "é", "\r", ",", "[", "]"}
	for i := 0; i < 5000; i++ {
		var b strings.Builder
		for j := rng.Intn(12); j >= 0; j-- {
			b.WriteString(pieces[rng.Intn(len(pieces))])
		}
		_, _, _ = ParseAction(b.String())
		mutated := []byte(seed)
		mutated[rng.Intn(len(mutated))] = byte(rng.Intn(256))
		_, _, _ = ParseAction(string(mutated))
		_, _, _ = ParseAction(seed[:rng.Intn(len(seed))])
	}
}

func TestRejectNonStringFields(t *testing.T) {
	for _, body := range []string{
		`{"tool":"read_file","path":null}`,
		`{"tool":"read_file","path":5}`,
		`{"tool":"write_file","path":"a","content":null}`,
		`{"tool":"replace","path":"a","old":"x","new":null}`,
		`{"tool":"replace","path":"a","old":null,"new":"y"}`,
		`{"tool":"run","command":null}`,
		`{"tool":"search","pattern":null}`,
		`{"tool":"done","summary":null}`,
		`{"tool":null}`,
	} {
		if _, _, err := ParseAction(block(body)); err == nil {
			t.Errorf("%s should be rejected", body)
		}
	}
	act, _, err := ParseAction(block(`{"tool":"write_file","path":"a","content":""}`))
	if err != nil || !act.hasContent {
		t.Fatalf("empty string content must stay valid: %v", err)
	}
}

func TestNestedActionFenceIsNotAnAction(t *testing.T) {
	quoted := "Example:\n```go\nx := \"\"\n```muse-action\n{\"tool\":\"run\",\"command\":\"rm -rf .\"}\n```\n```\nDone.\n"
	if _, _, err := ParseAction(quoted); err == nil || !strings.Contains(err.Error(), "no ```muse-action") {
		t.Fatalf("quoted action in a go fence counted: %v", err)
	}
	four := "````markdown\n" + block(`{"tool":"run","command":"x"}`) + "\n````\n" + block(`{"tool":"done","summary":"ok"}`)
	act, _, err := ParseAction(four)
	if err != nil || act.Tool != ToolDone {
		t.Fatalf("only the real action after a 4-backtick fence counts: %v %+v", err, act)
	}
	tilde := "~~~\n" + block(`{"tool":"run","command":"x"}`) + "\n~~~\n"
	if _, _, err := ParseAction(tilde); err == nil {
		t.Fatal("action inside a tilde fence counted")
	}
}
