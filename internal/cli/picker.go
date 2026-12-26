package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/JITGuard/jitguard-cli/internal/api"
)

const (
	maxPromptAttempts  = 10
	maxPromptLineBytes = 4096
)

func promptWriter(out *Output) io.Writer {
	if out.IsJSON() {
		return out.Stderr()
	}
	return out.Stdout()
}

// readPromptLine writes prompt and reads one line without buffering past the
// newline, so callers can prompt several times from the same reader.
func readPromptLine(ctx context.Context, in io.Reader, w io.Writer, prompt string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if _, err := io.WriteString(w, prompt); err != nil {
		return "", err
	}
	buffer := make([]byte, 0, 64)
	one := make([]byte, 1)
	for {
		n, err := in.Read(one)
		if n > 0 {
			switch one[0] {
			case '\n':
				if err := ctx.Err(); err != nil {
					return "", err
				}
				return strings.TrimSpace(string(buffer)), nil
			case '\r':
			default:
				buffer = append(buffer, one[0])
				if len(buffer) > maxPromptLineBytes {
					return "", errors.New("interactive input line is too long")
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				if len(buffer) == 0 {
					return "", io.EOF
				}
				return strings.TrimSpace(string(buffer)), nil
			}
			return "", err
		}
	}
}

func pickActivePromotion(ctx context.Context, inv *Invocation, client *api.Client, action string) (api.ActivePromotion, error) {
	promotions, err := client.ListActivePromotions(ctx)
	if err != nil {
		var upgradeErr *api.VersionUnsupportedError
		if errors.As(err, &upgradeErr) {
			return api.ActivePromotion{}, err
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, api.ErrNotLoggedIn) || errors.Is(err, api.ErrSessionExpired) {
			return api.ActivePromotion{}, err
		}
		return api.ActivePromotion{}, fmt.Errorf("could not list your active Promotions: %w", err)
	}
	if len(promotions) == 0 {
		return api.ActivePromotion{}, fmt.Errorf("you have no active Promotions to %s", action)
	}
	writer := promptWriter(inv.Output)
	fmt.Fprintln(writer, "Your active Promotions:")
	for i, promotion := range promotions {
		account := promotion.AccountName
		if account == "" {
			account = promotion.AccountID
		} else if promotion.AccountID != "" {
			account = fmt.Sprintf("%s (%s)", promotion.AccountName, promotion.AccountID)
		}
		permissionSet := promotion.PermissionSetName
		if permissionSet == "" {
			permissionSet = promotion.PermissionSetArn
		}
		if promotion.ExpiresAt != "" {
			fmt.Fprintf(writer, "  %d) %s - %s / %s (expires %s)\n", i+1, promotion.PromotionID, account, permissionSet, promotion.ExpiresAt)
		} else {
			fmt.Fprintf(writer, "  %d) %s - %s / %s\n", i+1, promotion.PromotionID, account, permissionSet)
		}
	}
	prompt := fmt.Sprintf("Select a Promotion [1-%d]: ", len(promotions))
	for attempt := 0; attempt < maxPromptAttempts; attempt++ {
		line, err := readPromptLine(ctx, inv.App.deps.Stdin, writer, prompt)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return api.ActivePromotion{}, errors.New("no Promotion selected")
			}
			return api.ActivePromotion{}, err
		}
		if index, parseErr := strconv.Atoi(line); parseErr == nil && index >= 1 && index <= len(promotions) {
			return promotions[index-1], nil
		}
		for _, promotion := range promotions {
			if line != "" && line == promotion.PromotionID {
				return promotion, nil
			}
		}
		fmt.Fprintf(writer, "Please enter a number between 1 and %d.\n", len(promotions))
	}
	return api.ActivePromotion{}, fmt.Errorf("no valid Promotion selected after %d attempts", maxPromptAttempts)
}

func promptAdditionalDuration(ctx context.Context, inv *Invocation) (int, error) {
	writer := promptWriter(inv.Output)
	const prompt = "Additional duration (for example 30m, 2h, 1.5): "
	for attempt := 0; attempt < maxPromptAttempts; attempt++ {
		line, err := readPromptLine(ctx, inv.App.deps.Stdin, writer, prompt)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return 0, errors.New("no duration entered")
			}
			return 0, err
		}
		seconds, parseErr := parseDurationSeconds(line)
		if parseErr == nil {
			return seconds, nil
		}
		fmt.Fprintf(writer, "%v\n", parseErr)
	}
	return 0, fmt.Errorf("no valid duration entered after %d attempts", maxPromptAttempts)
}
