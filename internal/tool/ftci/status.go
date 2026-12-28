package ftci

import (
	"os"

	"github.com/kayis-rahman/ft-axi/internal/cijob"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

var readProcs = cijob.Read

// status writes nothing when the process table cannot be read, so that no
// answer ever reads as no job.
func status(d *toon.Doc) error {
	procs, err := readProcs()
	if err != nil {
		return err
	}
	var rows [][]any
	for _, j := range cijob.Jobs(procs, os.Getpid()) {
		rows = append(rows, []any{j.PID, j.Runner})
	}
	d.Field("running", len(rows) > 0)
	d.Table("jobs", "0 running", []string{"pid", "runner"}, rows)
	return nil
}
