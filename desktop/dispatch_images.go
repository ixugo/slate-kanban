package desktop

import (
	"context"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"

	"slate-kanban/internal/core/kanban"
)

// Only accept explicit Markdown references to simple names in this run's private directory.
// Never open a path supplied in an agent's summary or in a card.
var stagedImage = regexp.MustCompile(`!\[[^\]\n]*\]\((slate-upload:([a-zA-Z0-9_-][a-zA-Z0-9_.-]{0,127}))\)`)

// Screenshot errors are deliberately fixed, actionable messages: host paths,
// receipt text, and raw storage errors must not reach prompts or card comments.
type screenshotFailure string

func (err screenshotFailure) Error() string { return string(err) }

const (
	screenshotMissing    = screenshotFailure("Staged screenshot is missing or inaccessible. Capture the file in the current staging directory.")
	screenshotNotRegular = screenshotFailure("Staged screenshot is not a regular file. Copy a real image, not a symlink or directory.")
	screenshotTooLarge   = screenshotFailure("Staged screenshot exceeds 5 MiB. Prefer lossless WebP or crop irrelevant areas; preserve readable text at original pixel density.")
	screenshotInvalid    = screenshotFailure("Screenshot is empty or not PNG, JPEG, GIF or WebP. Re-export lossless WebP, or PNG if unavailable.")
	screenshotSave       = screenshotFailure("Screenshot upload could not be saved. Retry the attachment upload.")
	screenshotCount      = screenshotFailure("More than 12 screenshots were referenced. Select the necessary evidence.")
	screenshotReference  = screenshotFailure("Receipt contains an unsupported local image reference. Use a simple staged screenshot filename or an uploaded attachment; never link a local path.")
)

func (d *dispatchRun) uploadScreenshots(ctx context.Context, job dispatchJob, root *os.Root, reply *dispatchReply) error {
	urls := make(map[string]string)
	fields := []*string{&reply.Summary, &reply.Items}
	replaceKnown := func() {
		for _, field := range fields {
			*field = stagedImage.ReplaceAllStringFunc(*field, func(md string) string {
				match := stagedImage.FindStringSubmatch(md)
				if url, ok := urls[match[2]]; ok {
					return strings.TrimSuffix(md, match[1]+")") + url + ")"
				}
				return md
			})
		}
	}
	// Preserve successfully staged evidence even when a later screenshot fails.
	defer replaceKnown()
	for _, field := range fields {
		for _, match := range stagedImage.FindAllStringSubmatch(*field, -1) {
			name := match[2]
			if _, ok := urls[name]; ok {
				continue
			}
			if len(urls) >= 12 {
				return screenshotCount
			}
			data, err := readScreenshot(root, name)
			if err != nil {
				return err
			}
			item, err := d.core.SaveAttachment(ctx, job.actor(), job.boardID, data)
			if err != nil {
				switch {
				case errors.Is(err, kanban.ErrAttachmentTooLarge):
					return screenshotTooLarge
				case errors.Is(err, kanban.ErrInvalidInput):
					return screenshotInvalid
				default:
					return screenshotSave
				}
			}
			urls[name] = "/api/v1/attachments/" + item.Token
			reply.uploadedScreenshotTokens = append(reply.uploadedScreenshotTokens, item.Token)
		}
	}
	replaceKnown()
	for _, field := range fields {
		if err := kanban.CheckLocalImages(*field); err != nil {
			return screenshotReference
		}
	}
	return nil
}

func readScreenshot(root *os.Root, name string) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, screenshotMissing
	}
	if !info.Mode().IsRegular() {
		return nil, screenshotNotRegular
	}
	if info.Size() > kanban.MaxAttachmentBytes {
		return nil, screenshotTooLarge
	}
	if info.Size() == 0 {
		return nil, screenshotInvalid
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, screenshotMissing
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, kanban.MaxAttachmentBytes+1))
	if err != nil {
		return nil, screenshotMissing
	}
	if len(data) > kanban.MaxAttachmentBytes {
		return nil, screenshotTooLarge
	}
	return data, nil
}

// An unavailable screenshot cannot turn a real, independently established
// failed review into a host failure. Only remove well-formed unresolved staged
// references; never publish unsafe local links or change a passing verdict.
func retainFailedScreenshotReceipt(reply *dispatchReply, cause error) bool {
	if reply.Outcome != "failed" && reply.Outcome != "blocked" {
		return false
	}
	if !stagedImage.MatchString(reply.Summary) && !stagedImage.MatchString(reply.Items) {
		return false
	}
	if strings.TrimSpace(stagedImage.ReplaceAllString(reply.Summary, "")) == "" {
		return false
	}
	summary := stagedImage.ReplaceAllString(reply.Summary, "[screenshot unavailable]")
	items := stagedImage.ReplaceAllString(reply.Items, "[screenshot unavailable]")
	if kanban.CheckLocalImages(summary) != nil || kanban.CheckLocalImages(items) != nil {
		return false
	}
	reply.Summary = summary + "\n\nScreenshot evidence incomplete; the unavailable images were not attached. " + cause.Error()
	reply.Items = items
	return true
}

// If the actual resource-file write failed, retry the failed verdict once
// without the just-staged evidence. Do not remove historical images or pass.
func omitFailedReviewScreenshots(reply *dispatchReply, token string) bool {
	if reply.Outcome != "failed" {
		return false
	}
	found := false
	for _, t := range reply.uploadedScreenshotTokens {
		if t == token {
			found = true
		}
	}
	if !found {
		return false
	}
	for _, t := range reply.uploadedScreenshotTokens {
		ref := regexp.MustCompile(`!\[[^\]\n]*\]\(/api/v1/attachments/` + regexp.QuoteMeta(t) + `\)`)
		reply.Summary = ref.ReplaceAllString(reply.Summary, "[screenshot unavailable]")
	}
	if kanban.CheckLocalImages(reply.Summary) != nil {
		return false
	}
	reply.Summary += "\n\nScreenshot evidence incomplete: the board resource directory could not save the new screenshots. The failed verdict is preserved; reattach screenshots after fixing storage."
	return true
}
