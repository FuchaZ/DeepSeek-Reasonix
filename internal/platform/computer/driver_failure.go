package computer

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"reasonix/internal/base/textutil"
)

type driverStatus struct {
	Effect   string          `json:"effect"`
	Code     string          `json:"code"`
	Hint     string          `json:"hint"`
	Reason   string          `json:"reason"`
	NextCall *DriverNextCall `json:"next_call"`
}

func checkDriverResult(result DriverResult) error {
	var status driverStatus
	if len(result.Structured) > 0 {
		if err := json.Unmarshal(result.Structured, &status); err != nil {
			return fail(CodeFailed, "invalid CUA structured result")
		}
	}
	if !result.IsError && status.Effect != "refused" {
		return nil
	}
	// The hint is what to try next and never stands in for the refusal's own
	// cause, which reads from the reason fields or the prose result.
	hint, call := status.Hint, status.NextCall
	code, reason := status.Code, refusalReason(status, result.Content)
	detail := "CUA refused the operation"
	if code != "" {
		detail += " (" + ShownBundle(code) + ")"
	}
	boundedReason := ""
	if reason != "" {
		bounded, _ := textutil.BoundLiteral(reason, textutil.PreviewLimit{Graphemes: 2048, Lines: 1})
		boundedReason = strings.TrimSpace(bounded)
		detail += ": " + fmt.Sprintf("%q", boundedReason)
	}
	guidanceHint := hint
	if hint != "" && strings.Contains(boundedReason, hint) {
		guidanceHint = ""
	}
	detail += nextGuidance(guidanceHint, call)
	return &Failure{Code: CodeDriverRefused, Detail: detail}
}

// CUA appends the structured hint to the refusal prose for text-only clients;
// the adapter renders that hint itself, so the copy is removed before quoting.
func refusalReason(status driverStatus, content []DriverContent) string {
	reason := status.Reason
	if i := slices.IndexFunc(content, func(c DriverContent) bool { return c.Type == "text" && c.Text != "" }); i >= 0 {
		reason = content[i].Text
	}
	if status.Hint != "" {
		if head, ok := strings.CutSuffix(strings.TrimSpace(reason), "\nNext: "+status.Hint); ok {
			reason = head
		}
	}
	return reason
}
