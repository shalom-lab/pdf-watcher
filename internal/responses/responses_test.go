package responses

import (
	"strings"
	"testing"
)

func TestEndpointMigration(t *testing.T) {
	for old, want := range map[string]string{
		"https://api.openai.com/v1/chat/completions":                       OpenAI,
		"https://api.deepseek.com/v1/chat/completions/":                    DeepSeek,
		"https://api.deepseek.com/chat/completions":                        DeepSeek,
		"https://gateway.example/prefix%2Faccount/v1/chat/completions?q=1": "https://gateway.example/prefix%2Faccount/v1/responses?q=1",
		DeepSeek: DeepSeek, OpenAI: OpenAI,
	} {
		if got := Endpoint(old); got != want {
			t.Errorf("%s: got %s, want %s", old, got, want)
		}
	}
}

func TestFinalOutputOnly(t *testing.T) {
	const output = `[{"type":"reasoning","content":[{"type":"output_text","text":"ignore"}]},{"type":"message","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"ignore"}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"O"},{"type":"output_text","text":"K"}]}]`
	for _, status := range []string{"completed", "incomplete", "failed"} {
		answer, err := OutputText(strings.NewReader(`{"status":"` + status + `","output":` + output + `}`))
		if status == "completed" && (err != nil || answer != "OK") {
			t.Fatalf("%q %v", answer, err)
		}
		if status != "completed" && err == nil {
			t.Fatalf("accepted %s result", status)
		}
	}
}
