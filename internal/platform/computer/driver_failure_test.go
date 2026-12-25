package computer

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDriverRefusalReasonIsQuotedAndBounded(t *testing.T) {
	err := checkDriverResult(DriverResult{IsError: true, Content: []DriverContent{{Type: "text", Text: "source\n\x00" + strings.Repeat("x", 10000)}}})
	if CodeOf(err) != CodeDriverRefused {
		t.Fatal(err)
	}
	if strings.ContainsAny(err.Error(), "\n\x00") || len(err.Error()) > 2300 {
		t.Fatalf("unsafe diagnostic of %d bytes", len(err.Error()))
	}
}

func TestDriverRefusalReasonIsCutOnACharacterBoundary(t *testing.T) {
	// 3,000 three-byte characters: the grapheme budget cuts mid-string, and the
	// cut lands between characters, never inside one.
	reason := strings.Repeat("测", 3000)
	err := checkDriverResult(DriverResult{IsError: true, Content: []DriverContent{{Type: "text", Text: reason}}})
	if CodeOf(err) != CodeDriverRefused {
		t.Fatal(err)
	}
	if msg := err.Error(); strings.ContainsRune(msg, utf8.RuneError) || !strings.Contains(msg, strings.Repeat("测", 2047)+"…") {
		t.Fatalf("refusal reason was not cut cleanly: %q", msg)
	}
}

func TestDriverRefusalDoesNotRepeatTheAppendedHint(t *testing.T) {
	const hint = `No background route for this action. Try an element action, invoke_menu, a shortcut or the browser tools first. Retry with delivery_mode:"foreground" only if the user allows the window to come forward. Otherwise report the step as blocked.`
	const reason = `Background delivery is not available for target window class 'Chrome_WidgetWin_1' on this event kind (key_combo). Retry this action with delivery_mode:"foreground"; Cua Driver will activate the target for the action and restore the previous foreground afterward.`
	structured, err := json.Marshal(map[string]any{
		"effect": "refused",
		"code":   "background_unavailable",
		"hint":   hint,
		"next_call": map[string]any{
			"tool":      "get_window_state",
			"arguments": map[string]any{"pid": 1, "window_id": 2},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	err = checkDriverResult(DriverResult{
		IsError:    true,
		Structured: structured,
		Content:    []DriverContent{{Type: "text", Text: reason + "\nNext: " + hint}},
	})
	if CodeOf(err) != CodeDriverRefused {
		t.Fatal(err)
	}
	detail := err.Error()
	if n := strings.Count(detail, hint); n != 1 {
		t.Fatalf("hint repeated %d times: %s", n, detail)
	}
	if strings.Contains(detail, "Next:") || strings.Contains(detail, `\u{a}`) {
		t.Fatalf("appended next line leaked into the reason: %s", detail)
	}
	for _, want := range []string{"background_unavailable", "Background delivery is not available", " — next: ", "try get_window_state"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("refusal detail misses %q: %s", want, detail)
		}
	}
}
