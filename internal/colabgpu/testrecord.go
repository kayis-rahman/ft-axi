package colabgpu

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// testRecord is one `colab test` call, or one `test run` that came to ask Colab.
// Its file is never trimmed, unlike the run logs, and holds no command or file text: Refused and Failed take only words
// written in this package and its command, since an error's own text can quote
// test output or paths.
type testRecord struct {
	Time    time.Time `json:"time"`
	Repo    string    `json:"repo"`
	Owner   string    `json:"owner"`
	Account string    `json:"account"` // empty when no runtime was taken
	// LineWait is set only by `test run`, which queues before it asks Colab.
	LineWait int    `json:"line_wait_seconds"`
	Queue    int    `json:"queue_seconds"` // asking for and waiting on a runtime
	Run      int    `json:"run_seconds"`   // sending, setup and tests
	Exit     *int   `json:"exit"`          // the command's status; null when none was reported
	Refused  string `json:"refused"`       // why nothing was run
	Failed   string `json:"failed"`        // what went wrong in a run that was not refused
	Reused   bool   `json:"reused"`
}

// declined marks an error as a refusal with its recorded reason.
type declined struct {
	reason string
	err    error
}

func (d *declined) Error() string { return d.err.Error() }
func (d *declined) Unwrap() error { return d.err }

func (t *Tool) newRecord(repo string) testRecord {
	owner, _ := OwnerSlug(t.Owner)
	return testRecord{Time: time.Now(), Repo: repo, Owner: owner}
}

// RecordRefusal records a test call refused before Test could be asked.
func (t *Tool) RecordRefusal(repo, reason string) {
	r := t.newRecord(repo)
	r.Refused = reason
	t.record(r)
}

// record appends r beside the units ledger. A failure is only logged: it must
// not turn a passed run into a failed one.
func (t *Tool) record(r testRecord) {
	err := func() error {
		line, err := json.Marshal(r)
		if err != nil {
			return err
		}
		dir := filepath.Dir(t.Ledger)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		f, err := os.OpenFile(filepath.Join(dir, "test-runs.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		// One write, so calls that end together do not split each other's lines.
		_, err = f.Write(append(line, '\n'))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		return err
	}()
	if err != nil {
		t.logf("this run is not in the run record: %v", err)
	}
}
