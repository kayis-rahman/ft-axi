//go:build darwin

package cleanup

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// workingCopy makes a git checkout with the ignore rules and tracked files given.
func workingCopy(t *testing.T, path, ignore string, tracked ...string) {
	t.Helper()
	write(t, filepath.Join(path, "src/main.go"), 1)
	if err := os.WriteFile(filepath.Join(path, ".gitignore"), []byte(ignore), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range tracked {
		write(t, filepath.Join(path, name), 1)
	}
	for _, args := range [][]string{{"init", "-q"}, append([]string{"add", "-f", ".gitignore", "src"}, tracked...)} {
		if out, err := exec.Command("/usr/bin/git", append([]string{"-C", path}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
}

// internalDisk is a computer with no extra drive whose disk is full.
func internalDisk(t *testing.T) (Options, string) {
	t.Helper()
	d := drive(t)
	d.Temp, d.Internal = "", true
	opt := options(d)
	opt.Worktrees = filepath.Join(d.Root, "worktrees")
	opt.Floor = 1000
	opt.Free = func(string) (int64, error) { return 0, nil }
	return opt, opt.Worktrees
}

// Intent (the task's goal): when low on space, the git-ignored node_modules,
// out, target and .build folders of an idle working copy go. Never tracked or
// new source.
func TestLowSpaceTakesOnlyIgnoredOutput(t *testing.T) {
	opt, root := internalDisk(t)
	copy := filepath.Join(root, "aaaa1111")
	workingCopy(t, copy, "node_modules/\n/out/\n/target/\n.build/\ndist/\nweb/out/\nclone/out/\nkit/out/*\n!kit/out/new.go\nforced/target/\n",
		"tracked/out/a.go", "forced/target/kept.go")
	gone := []string{
		write(t, filepath.Join(copy, "node_modules/pkg/index.js"), 10),
		write(t, filepath.Join(copy, "web/node_modules/pkg/index.js"), 10),
		write(t, filepath.Join(copy, "out/app.bin"), 10),
		write(t, filepath.Join(copy, "target/debug/app"), 10),
		write(t, filepath.Join(copy, ".build/checkouts/dep/.git/HEAD"), 10),
		// Ignored output under a folder that holds source.
		write(t, filepath.Join(copy, "tracked/node_modules/x"), 10),
	}
	kept := []string{
		filepath.Join(copy, "src/main.go"),
		filepath.Join(copy, "tracked/out/a.go"),
		filepath.Join(copy, "forced/target/kept.go"),
		write(t, filepath.Join(copy, "forced/target/built"), 10),
		write(t, filepath.Join(copy, "kit/out/new.go"), 10),
		write(t, filepath.Join(copy, "fresh/out/new.go"), 10),
		// Ignored, but not a name this rule takes.
		write(t, filepath.Join(copy, "dist/page"), 10),
		// A clone inside ignored output may hold unpushed work.
		write(t, filepath.Join(copy, "clone/out/repo/.git/HEAD"), 10),
		// Not a checkout, so git cannot say what is ignored.
		write(t, filepath.Join(root, "plain/node_modules/x"), 10),
	}
	video := write(t, filepath.Join(copy, "web/out/take.mp4"), 7)

	dry := opt
	dry.DryRun = true
	rep := mustRun(t, dry)
	if len(rep.Removed) != 7 || !there(gone[0]) || !there(video) {
		t.Fatalf("dry run: would remove %+v", rep.Removed)
	}

	rep = mustRun(t, opt)
	for _, path := range gone {
		if there(path) {
			t.Errorf("%s stayed (%+v)", path, rep)
		}
	}
	for _, path := range kept {
		if !there(path) {
			t.Errorf("%s was deleted (%+v)", path, rep)
		}
	}
	if !there(filepath.Join(opt.Drives[0].Root, "Archive/worktree-videos/aaaa1111/web/out/take.mp4")) {
		t.Error("the video was not moved to the archive")
	}
}

// Intent (the task's goal): only in copies nothing has written for 24 hours and
// no program holds, and only under the floor, on a computer with no extra drive.
func TestLowSpaceLeavesCopiesInUseAndRecent(t *testing.T) {
	opt, root := internalDisk(t)
	output := map[string]string{}
	for _, name := range []string{"idle", "recent", "held"} {
		copy := filepath.Join(root, name)
		workingCopy(t, copy, "node_modules/\n")
		output[name] = write(t, filepath.Join(copy, "node_modules/x"), 10)
	}
	// Source written an hour ago keeps the copy's old packages.
	touch(t, filepath.Join(root, "recent/src/main.go"), time.Hour)
	// The program holds the copy, not the packages.
	start(t, filepath.Join(root, "held"), filepath.Join(root, "held"), "/bin/sleep", "60")

	enough := opt
	enough.Free = func(string) (int64, error) { return 2000, nil }
	extra := opt
	extra.Drives = []Drive{{Root: opt.Drives[0].Root}}
	for name, o := range map[string]Options{"over the floor": enough, "an extra drive": extra} {
		if mustRun(t, o); !there(output["idle"]) {
			t.Fatalf("%s: packages were deleted", name)
		}
	}
	mustRun(t, opt)
	if there(output["idle"]) || !there(output["recent"]) || !there(output["held"]) {
		t.Errorf("idle %v recent %v held %v", there(output["idle"]), there(output["recent"]), there(output["held"]))
	}
}

// Intent: the floor deletes no more than needed, so the longest idle copy goes
// first and the next one stays once the space is back.
func TestLowSpaceStopsAtTheFloorBetweenCopies(t *testing.T) {
	opt, root := internalDisk(t)
	var files []string
	for _, name := range []string{"first", "second"} {
		copy := filepath.Join(root, name)
		workingCopy(t, copy, "node_modules/\n")
		files = append(files, write(t, filepath.Join(copy, "node_modules/x"), 500))
		// Status times are the real clock's: the second copy is written later.
		time.Sleep(20 * time.Millisecond)
	}
	opt.Free = filled(100_000)
	free, err := opt.Free(opt.Drives[0].Root)
	if err != nil {
		t.Fatal(err)
	}
	opt.Floor = free + 100
	rep := mustRun(t, opt)
	if there(files[0]) || !there(files[1]) || rep.Short {
		t.Errorf("first %v second %v short %v", there(files[0]), there(files[1]), rep.Short)
	}
}
