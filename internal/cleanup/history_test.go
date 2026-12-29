//go:build darwin

package cleanup

import (
	"path/filepath"
	"testing"
	"time"
)

// Intent (the task's goal): Claude history under ~/.claude/projects older than
// 14 days is deleted. Claude's memory notes are not history, and a conversation
// written to lately stays whole.
func TestOldClaudeConversationsGo(t *testing.T) {
	d := drive(t)
	projects := filepath.Join(d.Root, "projects")
	project := filepath.Join(projects, "-Users-someone-app")
	old := write(t, filepath.Join(project, "11111111-1111-4111-8111-111111111111.jsonl"), 100)
	oldSide := write(t, filepath.Join(project, "11111111-1111-4111-8111-111111111111/subagents/agent-a.jsonl"), 100)
	resumed := write(t, filepath.Join(project, "22222222-2222-4222-8222-222222222222.jsonl"), 100)
	resumedSide := write(t, filepath.Join(project, "22222222-2222-4222-8222-222222222222/tool-results/a.txt"), 100)
	held := write(t, filepath.Join(project, "33333333-3333-4333-8333-333333333333.jsonl"), 100)
	note := write(t, filepath.Join(project, "memory/MEMORY.md"), 100)
	other := write(t, filepath.Join(project, "notes/keep.md"), 100)
	unnamed := write(t, filepath.Join(project, "history.jsonl"), 100)

	opt := options(d)
	opt.History, opt.HistoryAge = projects, 14*24*time.Hour
	// Fifteen days after the files were written.
	opt.Now = time.Now().Add(15 * 24 * time.Hour)
	chtimes(t, resumed, opt.Now.Add(-time.Hour))
	start(t, held, d.Root, "/usr/bin/tail", "-f", held)

	opt.DryRun = true
	if rep := mustRun(t, opt); len(rep.Removed) != 2 || !there(old) || !there(oldSide) {
		t.Fatalf("dry run: %+v", rep)
	}
	opt.DryRun = false
	rep := mustRun(t, opt)
	if there(old) || there(oldSide) || rep.Freed() != 200 {
		t.Errorf("the old conversation stayed: %+v", rep)
	}
	for _, path := range []string{resumed, resumedSide, held, note, other, unnamed} {
		if !there(path) {
			t.Errorf("%s was deleted", path)
		}
	}
}

// Intent (the task's goal): only history older than 14 days goes.
func TestClaudeConversationsUnderTheAgeStay(t *testing.T) {
	d := drive(t)
	projects := filepath.Join(d.Root, "projects")
	young := write(t, filepath.Join(projects, "app/11111111-1111-4111-8111-111111111111.jsonl"), 100)
	opt := options(d)
	opt.History, opt.HistoryAge = projects, 14*24*time.Hour
	opt.Now = time.Now().Add(13 * 24 * time.Hour)
	if rep := mustRun(t, opt); len(rep.Removed) != 0 || !there(young) {
		t.Fatalf("%+v", rep)
	}
}

// Intent (the task's goal): a warning when one task's temporary folder passes
// the size. It deletes nothing, and the owner is told once a day.
func TestLargeTaskTemporaryFolderIsWarnedOf(t *testing.T) {
	d := drive(t)
	crew := filepath.Join(d.Root, "crewmates")
	big := write(t, filepath.Join(crew, "aaaa1111/temp/copy/data"), 2<<20)
	// Each under the size, though together over it: the size is one task's.
	write(t, filepath.Join(crew, "bbbb2222/temp/a"), 600<<10)
	write(t, filepath.Join(crew, "cccc3333/temp/a"), 600<<10)
	// Only the temporary folder counts.
	write(t, filepath.Join(crew, "dddd4444/evidence/demo"), 2<<20)

	opt := options(d)
	opt.TaskTemps, opt.TempWarn = crew, 1<<20
	db := record(t, "('aaaa1111','t','working','IRON-9')")
	opt.TaskKeys = func() (map[string]string, error) { return TaskKeys(db) }
	rep := mustRun(t, opt)
	if len(rep.Large) != 1 || rep.Large[0].Task != "IRON-9" || rep.Large[0].Size < 2<<20 || len(rep.Removed) != 0 || !there(big) {
		t.Fatalf("%+v", rep)
	}

	file := filepath.Join(d.Root, "notices.json")
	now := time.Now()
	tell := func(after time.Duration) []string {
		t.Helper()
		texts, err := RecordLarge(file, rep, opt.TempWarn, now.Add(after))
		if err != nil {
			t.Fatal(err)
		}
		return texts
	}
	want := "Task IRON-9's temporary folder holds 2 MB, over 1 MB. Nothing was deleted."
	if got := tell(0); len(got) != 1 || got[0] != want {
		t.Fatalf("told %q", got)
	}
	if got := tell(time.Hour); len(got) != 0 {
		t.Errorf("told again within the day: %q", got)
	}
	if got := tell(25 * time.Hour); len(got) != 1 {
		t.Errorf("not told a day later: %q", got)
	}
	// A warning about a task does not count as one about low space.
	text, err := Record(file, Report{Low: true, Short: true, Free: 10}, 100, now.Add(26*time.Hour))
	if err != nil || text == "" {
		t.Errorf("low space went untold after a task warning: %q %v", text, err)
	}
}
