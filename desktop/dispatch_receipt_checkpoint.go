package desktop

import (
	"errors"
	"os"
	"path/filepath"
)

// keepUncommittedReceipt saves accepted but not committed evidence in the
// card/role/host's private session. It never uploads or advances the card.
// Only explicitly referenced, bounded regular screenshots may be retained.
func keepUncommittedReceipt(session dispatchSession, images *os.Root, raw []byte, review bool) (string, error) {
	if session.dir == "" {
		return "", nil
	}
	reply, err := parseStructuredReceipt(raw, review)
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
