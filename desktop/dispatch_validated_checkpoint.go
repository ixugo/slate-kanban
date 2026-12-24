package desktop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slate-kanban/internal/core/kanban"
)

// validatedReceiptCheckpoint is a diagnostic stage, not a final approval.
// Recovery must independently recheck this fence, native terminal state,
// actual checkout and current lease, then apply through normal Core handoff.
// Never import this file alone as a completed dispatch after a crash.
type validatedReceiptCheckpoint struct {
	State           string `json:"state"`
	CardID          int64  `json:"card_id"`
	BoardID         int64  `json:"board_id"`
	ColumnID        int64  `json:"column_id"`
	Version         int64  `json:"version"`
	EngineerID      int64  `json:"engineer_id"`
	Iteration       int    `json:"iteration"`
	Actor           string `json:"actor"`
	Feedback        string `json:"feedback_digest"`
	InstructionHash string `json:"instruction_sha256"`
	Revision        string `json:"revision,omitempty"`
	Dirty           bool   `json:"dirty"`
	ReceiptHash     string `json:"receipt_sha256"`
	Review          bool   `json:"review"`
}

func checkpointHash(raw []byte) string { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }

func makeReceiptCheckpoint(card *kanban.CardDetail, actor kanban.Actor, revision string, dirty, review bool, raw []byte) validatedReceiptCheckpoint {
	return validatedReceiptCheckpoint{State: "validated_pending_native_completion", CardID: card.ID, BoardID: card.BoardID, ColumnID: card.ColumnID, Version: card.Version, EngineerID: card.ClaimEngineerID, Iteration: card.Iteration, Actor: actor.Name, Feedback: kanban.DispatchFeedbackDigest(card.Comments, actor.Name), InstructionHash: checkpointHash([]byte(card.ColumnInstruction)), Revision: revision, Dirty: dirty, ReceiptHash: checkpointHash(raw), Review: review}
}

// The manifest is the completion marker for the private evidence directory.
// A staged record preserves exact bytes but is not sufficient for auto-apply.
// All files are fsynced before the marker is published and before MCP ACK.
func keepValidatedReceipt(ctx context.Context, session dispatchSession, images *os.Root, raw []byte, checkpoint validatedReceiptCheckpoint) (string, error) {
	if session.dir == "" {
		return "", nil
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	dir, err := keepUncommittedReceipt(session, images, raw, checkpoint.Review)
	if err != nil {
		return dir, err
	}
	if err = filepath.WalkDir(dir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("unexpected checkpoint entry %q", entry.Name())
		}
		f, e := os.Open(path)
		if e != nil {
			return e
		}
		return errors.Join(f.Sync(), f.Close())
	}); err != nil {
		return dir, err
	}
	manifest, err := json.Marshal(checkpoint)
	if err != nil {
		return dir, err
	}
	if err = ctx.Err(); err != nil {
		return dir, err
	}
	tmp, err := os.CreateTemp(dir, ".stage-")
	if err != nil {
		return dir, err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(manifest)
	if err == nil {
		err = tmp.Sync()
	}
	err = errors.Join(err, tmp.Close())
	if err != nil {
		return dir, err
	}
	if err = os.Rename(tmp.Name(), filepath.Join(dir, "validated-stage.json")); err != nil {
		return dir, err
	}
	// Sync directories for restart durability on the supported local system.
	d, err := os.Open(dir)
	if err != nil {
		return dir, err
	}
	err = errors.Join(d.Sync(), d.Close())
	if err != nil {
		return dir, err
	}
	d, err = os.Open(session.dir)
	if err != nil {
		return dir, err
	}
	return dir, errors.Join(d.Sync(), d.Close())
}
