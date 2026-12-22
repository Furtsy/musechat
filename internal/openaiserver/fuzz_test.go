package openaiserver

import (
	"encoding/json"
	"testing"
)

func FuzzResponsesMessages(f *testing.F) {
	for _, seed := range []string{`"hello"`, `[{"role":"user","content":"hi"}]`, `[{"type":"input_text","text":"x"}]`, `{}`, `null`, `[]`} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = responsesMessages(json.RawMessage(data))
	})
}

func FuzzFlatten(f *testing.F) {
	f.Add("user", "hello")
	f.Add("assistant", "```go\nfmt.Println()\n```")
	f.Fuzz(func(t *testing.T, role, text string) {
		content, err := json.Marshal(map[string]string{"role": role, "content": text})
		if err != nil {
			t.Skip()
		}
		var m message
		if json.Unmarshal(content, &m) != nil {
			t.Skip()
		}
		_, _ = flatten([]message{m})
	})
}
