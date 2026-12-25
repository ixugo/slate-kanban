package desktop

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"

	"slate-kanban/internal/web/mcpapi"
)

// keepUncommittedReceipt saves accepted but not committed evidence in the
// card/role/host's private session. It never uploads or advances the card.
// Only explicitly referenced, bounded regular screenshots may be retained.
func keepUncommittedReceipt(session dispatchSession, images *os.Root, raw []byte, review bool) (string, error) {
	if session.dir == "" {
		return "", nil
	}
	reply, err := parseDispatchReceipt(raw, review, session.dual)
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(session.dir, "uncommitted-receipt-")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "receipt.json"), raw, 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	if images == nil || reply.structured == nil || len(reply.structured.Screenshots) == 0 {
		return dir, nil
	}
	screens := filepath.Join(dir, "screenshots")
	if err := os.Mkdir(screens, 0o700); err != nil {
		return dir, err
	}
	var saveErr error
	for _, shot := range reply.structured.Screenshots {
		// The canonical parser enforces a simple filename and the 12-item
		// maximum. readScreenshot rejects symlinks and bounds file size.
		data, err := readScreenshot(images, shot.Filename)
		if err == nil {
			err = os.WriteFile(filepath.Join(screens, shot.Filename), data, 0o600)
		}
		saveErr = errors.Join(saveErr, err)
	}
	return dir, saveErr
}

// preserveRejectedReceipt is diagnostics only: it must never turn a rejected
// dispatch into success or expose local file paths in a card's failure note.
func preserveRejectedReceipt(session dispatchSession, images *os.Root, raw []byte) {
	if _, err := keepRejectedReceipt(session, images, raw); err != nil {
		slog.Warn("could not fully preserve unaccepted receipt diagnostics")
	}
}

// keepRejectedReceipt cannot trust a malformed receipt's references. Inspect
// only the private flat screenshot staging directory, never any path in the
// model output. Retain at most 12 actual images, each at most 5 MiB, and inspect
// a bounded number of directory entries, even if the agent left junk there.
// Files remain under the same task/role/CLI session lifetime as existing
// checkpoints; they are not uploaded, linked or reused as approved evidence.
func keepRejectedReceipt(session dispatchSession, images *os.Root, raw []byte) (string, error) {
	if session.dir == "" {
		return "", nil
	}
	if len(raw) > mcpapi.ReceiptObservationLimit || !json.Valid(raw) || len(raw) == 0 || raw[0] != '{' {
		raw = nil
	}
	var entries []os.DirEntry
	if images != nil {
		f, err := images.Open(".")
		if err != nil {
			return "", err
		}
		entries, err = f.ReadDir(128)
		closeErr := f.Close()
		if err != nil && !errors.Is(err, io.EOF) {
			return "", errors.Join(err, closeErr)
		}
		if closeErr != nil {
			return "", closeErr
		}
	}
	dir, err := os.MkdirTemp(session.dir, "unaccepted-receipt-")
	if err != nil {
		return "", err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(dir)
		}
	}()
	// Mark the directory before any diagnostic bytes are written.
	if err := os.WriteFile(filepath.Join(dir, "UNACCEPTED"), []byte("Unaccepted dispatch. Diagnostic evidence only; not a handoff, approval, or authorization.\n"), 0o600); err != nil {
		return "", err
	}
	var saveErr error
	if len(raw) != 0 {
		if err := os.WriteFile(filepath.Join(dir, "rejected.json"), raw, 0o600); err != nil {
			saveErr = errors.Join(saveErr, err)
		} else {
			keep = true
		}
	}
	screens := filepath.Join(dir, "screenshots")
	count := 0
	for _, entry := range entries {
		if count >= 12 {
			break
		}
		name := entry.Name()
		if !entry.Type().IsRegular() || !safeCheckpointImageName.MatchString(name) {
			continue
		}
		data, err := readScreenshot(images, name)
		if err != nil || !validCheckpointImage(data) {
			continue
		}
		if count == 0 {
			if err := os.MkdirAll(screens, 0o700); err != nil {
				return dir, errors.Join(saveErr, err)
			}
		}
		if err := os.WriteFile(filepath.Join(screens, name), data, 0o600); err != nil {
			saveErr = errors.Join(saveErr, err)
			continue
		}
		count++
		keep = true
	}
	if !keep {
		return "", saveErr
	}
	return dir, saveErr
}

var safeCheckpointImageName = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_.-]{0,127}$`)

func validCheckpointImage(data []byte) bool {
	// Match the Core runtime screenshot size/decoder gate, not just its
	// upload MIME sniff. Bound decoded pixels before allocating image memory.
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > (32<<20)/cfg.Height {
		return false
	}
	switch format {
	case "png", "jpeg", "gif", "webp":
	default:
		return false
	}
	_, _, err = image.Decode(bytes.NewReader(data))
	return err == nil
}
