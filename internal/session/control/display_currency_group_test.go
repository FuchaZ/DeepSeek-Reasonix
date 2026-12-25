package control

import (
	"testing"

	"reasonix/internal/contract/event"
)

func TestCurrencyNoticeMovesTheQuoteContext(t *testing.T) {
	quote := &event.QuoteContext{}
	c := &Controller{}
	c.sink = event.Discard
	c.display.quoteContext = quote
	g := &DisplayCurrencyGroup{members: map[*Controller]struct{}{c: {}}}

	g.emitLocked(c, event.Event{Kind: event.Notice, Code: event.NoticeCodeDisplayCurrency, Detail: "CNY"})
	if quote.DisplayCurrency != "CNY" {
		t.Fatalf("quote display = %q, want CNY", quote.DisplayCurrency)
	}

	(*DisplayCurrencyGroup)(nil).emitLocked(c, event.Event{Kind: event.Notice, Code: event.NoticeCodeDisplayCurrency, Detail: ""})
	if quote.DisplayCurrency != "" {
		t.Fatalf("quote display = %q, want auto", quote.DisplayCurrency)
	}
}
