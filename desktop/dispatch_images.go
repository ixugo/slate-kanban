package desktop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"slate-kanban/internal/core/kanban"
)

// Only accept explicit Markdown references to simple names in this run's private directory.
// Never open a path supplied in an agent's summary or in a card.
var stagedImage = regexp.MustCompile(`!\[[^\]\n]*\]\((slate-upload:([a-zA-Z0-9_-][a-zA-Z0-9_.-]{0,127}))\)`)

func (d *dispatchRun) uploadScreenshots(ctx context.Context, job dispatchJob, root *os.Root, reply *dispatchReply) error {
	urls := make(map[string]string)
	for _, field := range []*string{&reply.Summary, &reply.Items} {
		for _, match := range stagedImage.FindAllStringSubmatch(*field, -1) {
			name := match[2]
			if _, ok := urls[name]; ok {
				continue
			}
			if len(urls) >= 12 {
				return errors.New("too many screenshots")
			}
			data, err := readScreenshot(root, name)
			if err != nil {
				return err
			}
			item, err := d.core.SaveAttachment(ctx, job.actor(), job.boardID, data)
			if err != nil {
				return err
			}
			urls[name] = "/api/v1/attachments/" + item.Token
		}
		*field = stagedImage.ReplaceAllStringFunc(*field, func(md string) string {
			match := stagedImage.FindStringSubmatch(md)
			return strings.TrimSuffix(md, match[1]+")") + urls[match[2]] + ")"
		})
		if err := kanban.CheckLocalImages(*field); err != nil {
			return err
		}
	}
	return nil
}

func readScreenshot(root *os.Root, name string) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > kanban.MaxAttachmentBytes {
		return nil, fmt.Errorf("invalid staged screenshot %q", name)
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, kanban.MaxAttachmentBytes+1))
}
