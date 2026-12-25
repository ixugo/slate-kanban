package desktop

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"uuid"
)

var errDualTurnUncertain = errors.New("dual-session native turn outcome uncertain")
var errDualTurnReconciled = errors.New("dual-session recovered native turn; previous input not resent")

// A new record is persisted BEFORE writing the mutating JSON-RPC request.
// A transport ACK is not completion, and a terminal turn is not a receipt.
// The hashes bind identity without copying model history or prompts to disk.
type dualTurnRecord struct {
	Sequence   int64                 `json:"sequence"`
	Role       string                `json:"role"`
	ClientID   string                `json:"client_id"`
	ThreadID   string                `json:"thread_id"`
	TurnID     string                `json:"turn_id,omitempty"`
	PromptHash string                `json:"prompt_hash"`
	State      string                `json:"state"`
	Terminal   string                `json:"terminal,omitempty"`
	Recovered  bool                  `json:"recovered,omitempty"`
	Anchor     *dispatchPromptAnchor `json:"anchor,omitempty"`
}

func dualRole(session dispatchSession) string {
	if session.reviewReceipt {
		return "review"
	}
	return "development"
}

func dualTurnFolder(s dispatchSession) string { return filepath.Join(s.dir, "native-turns") }
func dualTurnPath(s dispatchSession, seq int64) string {
	return filepath.Join(dualTurnFolder(s), fmt.Sprintf("%012d.json", seq))
}

func validDualTurn(s dispatchSession, r dualTurnRecord) bool {
	if r.Sequence <= 0 || r.Role != dualRole(s) || len(r.PromptHash) != 64 {
		return false
	}
	if _, e := uuid.Parse(r.ClientID); e != nil {
		return false
	}
	if _, e := uuid.Parse(r.ThreadID); e != nil {
		return false
	}
	if r.TurnID != "" {
		if _, e := uuid.Parse(r.TurnID); e != nil {
			return false
		}
	}
	switch r.State {
	case "send_unknown", "accepted", "consumed", "uncertain":
		return r.Terminal == ""
	case "terminal":
		return r.TurnID != "" && (r.Terminal == "completed" || r.Terminal == "failed" || r.Terminal == "interrupted")
	default:
		return false
	}
}

func lastDualTurn(s dispatchSession) (*dualTurnRecord, error) {
	entries, err := os.ReadDir(dualTurnFolder(s))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// Bound per-role ledger; fail closed rather than skipping an unrecognized file.
	var maxSeq int64
	for _, entry := range entries {
		if entry.IsDir() || !entry.Type().IsRegular() {
			return nil, errDualTurnUncertain
		}
		if strings.HasPrefix(entry.Name(), ".turn-") {
			continue
		} // interrupted atomic replacement
		if !strings.HasSuffix(entry.Name(), ".json") {
			return nil, errDualTurnUncertain
		}
		seq, e := strconv.ParseInt(strings.TrimSuffix(entry.Name(), ".json"), 10, 64)
		if e != nil || seq <= 0 || filepath.Base(dualTurnPath(s, seq)) != entry.Name() {
			return nil, errDualTurnUncertain
		}
		maxSeq = max(maxSeq, seq)
	}
	if maxSeq == 0 {
		return nil, nil
	}
	b, err := os.ReadFile(dualTurnPath(s, maxSeq))
	if err != nil {
		return nil, err
	}
	var record dualTurnRecord
	if err = json.Unmarshal(b, &record, json.RejectUnknownMembers(true)); err != nil || !validDualTurn(s, record) || record.Sequence != maxSeq {
		return nil, errDualTurnUncertain
	}
	return &record, nil
}

func syncDualFolder(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	err = errors.Join(f.Sync(), f.Close())
	return err
}

func beginDualTurn(s dispatchSession, thread, prompt string) (*dualTurnRecord, error) {
	last, err := lastDualTurn(s)
	if err != nil {
		return nil, err
	}
	seq := int64(1)
	if last != nil {
		if last.State != "terminal" || last.ThreadID != thread {
			return nil, errDualTurnUncertain
		}
		seq = last.Sequence + 1
	}
	if seq > 10000 {
		return nil, errDualTurnUncertain
	}
	r := &dualTurnRecord{Sequence: seq, Role: dualRole(s), ClientID: uuid.NewV4().String(), ThreadID: thread, PromptHash: promptHash(prompt), State: "send_unknown", Anchor: s.sentPromptAnchor}
	if !validDualTurn(s, *r) {
		return nil, errDualTurnUncertain
	}
	if err = os.MkdirAll(dualTurnFolder(s), 0o700); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(dualTurnPath(s, seq), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, errors.Join(errDualTurnUncertain, err)
	}
	_, err = f.Write(raw)
	err = errors.Join(err, f.Sync(), f.Close(), syncDualFolder(dualTurnFolder(s)))
	if err != nil {
		return nil, errors.Join(errDualTurnUncertain, err)
	}
	return r, nil
}

func updateDualTurn(s dispatchSession, r *dualTurnRecord) error {
	if !validDualTurn(s, *r) {
		return errDualTurnUncertain
	}
	last, err := lastDualTurn(s)
	if err != nil {
		return err
	}
	if last == nil || last.Sequence != r.Sequence || last.ClientID != r.ClientID || last.ThreadID != r.ThreadID || last.PromptHash != r.PromptHash || last.Terminal != "" && r.Terminal != last.Terminal || last.TurnID != "" && last.TurnID != r.TurnID {
		return errDualTurnUncertain
	}
	// Completed cannot become partial due to a late duplicate native event.
	if last.State == "terminal" && r.State != "terminal" {
		return errDualTurnUncertain
	}
	if last.State == "consumed" && r.State == "accepted" {
		return errDualTurnUncertain
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	dir := dualTurnFolder(s)
	f, err := os.CreateTemp(dir, ".turn-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), dualTurnPath(s, r.Sequence)); err != nil {
		return err
	}
	return syncDualFolder(dir)
}
