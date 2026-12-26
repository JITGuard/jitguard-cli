package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/requeststate"
)

type labeledValue struct {
	Label string
	Value string
}

func accountLabel(name, id string) string {
	name = strings.TrimSpace(name)
	id = strings.TrimSpace(id)
	switch {
	case id == "":
		return name
	case name == "" || name == id:
		return id
	default:
		return name + " (" + id + ")"
	}
}

func permissionSetLabel(name, arn string) string {
	name = strings.TrimSpace(name)
	arn = strings.TrimSpace(arn)
	if name == "" {
		return arn
	}
	return name
}

func formatTimestamp(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04:05 UTC")
}

func durationFromSeconds(seconds int) time.Duration {
	return time.Duration(seconds) * time.Second
}

func formatDuration(duration time.Duration) string {
	if duration < 0 {
		duration = 0
	}
	totalSeconds := int64(duration / time.Second)
	if totalSeconds < 60 {
		return fmt.Sprintf("%ds", totalSeconds)
	}
	totalMinutes := totalSeconds / 60
	if totalMinutes < 60 {
		return fmt.Sprintf("%dm", totalMinutes)
	}
	hours := totalMinutes / 60
	minutes := totalMinutes % 60
	if hours >= 24 {
		days := hours / 24
		hours = hours % 24
		if hours > 0 {
			return fmt.Sprintf("%dd %dh", days, hours)
		}
		return fmt.Sprintf("%dd", days)
	}
	if minutes > 0 {
		return fmt.Sprintf("%dh %dm", hours, minutes)
	}
	return fmt.Sprintf("%dh", hours)
}

func formatDurationSeconds(seconds int) string {
	if seconds <= 0 {
		return formatDuration(0)
	}
	return formatDuration(durationFromSeconds(seconds))
}

func approvalExpiryValue(summary api.RequestSummary) string {
	if summary.ApprovalExpiresAt == nil || summary.ApprovalExpiresAt.IsZero() {
		return "unknown"
	}
	return formatTimestamp(*summary.ApprovalExpiresAt)
}

func pendingApprovalExpiryField(detail *api.RequestDetail) (labeledValue, bool) {
	if detail.DisplayState != requeststate.DisplayPendingApproval {
		return labeledValue{}, false
	}
	return labeledValue{Label: "Approval expiry", Value: approvalExpiryValue(detail.RequestSummary)}, true
}

func promotionLifecycleFields(promotion *api.RequestPromotion) []labeledValue {
	fields := make([]labeledValue, 0, 3)
	if promotion == nil {
		return fields
	}
	if promotion.ExpiresAt != nil {
		fields = append(fields, labeledValue{Label: "Expires", Value: formatTimestamp(*promotion.ExpiresAt)})
	}
	if promotion.EndedAt != nil {
		fields = append(fields, labeledValue{Label: "Ended", Value: formatTimestamp(*promotion.EndedAt)})
	}
	if promotion.EndReason != "" {
		fields = append(fields, labeledValue{Label: "Reason code", Value: promotion.EndReason})
	}
	return fields
}
