// Command ft-axi is every tool in one program. It runs the tool its area
// words name, or, run through a link with a tool's old name, that tool.
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/invocation"
	"github.com/kayis-rahman/ft-axi/internal/oldnames"
	"github.com/kayis-rahman/ft-axi/internal/simlease"
	"github.com/kayis-rahman/ft-axi/internal/tool/fmbraveprofile"
	"github.com/kayis-rahman/ft-axi/internal/tool/fmcache"
	"github.com/kayis-rahman/ft-axi/internal/tool/fmcolabgpu"
	"github.com/kayis-rahman/ft-axi/internal/tool/fmguard"
	"github.com/kayis-rahman/ft-axi/internal/tool/fmlinefree"
	"github.com/kayis-rahman/ft-axi/internal/tool/fmnightlytimer"
	"github.com/kayis-rahman/ft-axi/internal/tool/fmoutside"
	"github.com/kayis-rahman/ft-axi/internal/tool/fmsheet"
	"github.com/kayis-rahman/ft-axi/internal/tool/fmsim"
	"github.com/kayis-rahman/ft-axi/internal/tool/fmstats"
	"github.com/kayis-rahman/ft-axi/internal/tool/fmstopfolder"
	"github.com/kayis-rahman/ft-axi/internal/tool/fmstorestimer"
	"github.com/kayis-rahman/ft-axi/internal/tool/fmtestlabtimer"
	"github.com/kayis-rahman/ft-axi/internal/tool/ftbackuptimer"
	"github.com/kayis-rahman/ft-axi/internal/tool/ftci"
	"github.com/kayis-rahman/ft-axi/internal/tool/ftcloud"
	"github.com/kayis-rahman/ft-axi/internal/tool/ftcodespace"
	"github.com/kayis-rahman/ft-axi/internal/tool/ftflow"
	"github.com/kayis-rahman/ft-axi/internal/tool/ftflowwalk"
	"github.com/kayis-rahman/ft-axi/internal/tool/fthealth"
	"github.com/kayis-rahman/ft-axi/internal/tool/ftinstall"
	"github.com/kayis-rahman/ft-axi/internal/tool/ftnames"
	"github.com/kayis-rahman/ft-axi/internal/tool/ftpermit"
	"github.com/kayis-rahman/ft-axi/internal/tool/ftprivacytimer"
	"github.com/kayis-rahman/ft-axi/internal/tool/ftrelease"
	"github.com/kayis-rahman/ft-axi/internal/tool/fttest"
	"github.com/kayis-rahman/ft-axi/internal/tool/ftupdate"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

type tool struct {
	area string // the words after ft-axi
	spec *axi.Tool
	run  func(args []string)
}

var tools = []tool{
	{"sim", &fmsim.Spec, fmsim.Main},
	{"browser", &fmbraveprofile.Spec, fmbraveprofile.Main},
	{"colab", &fmcolabgpu.Spec, fmcolabgpu.Main},
	{"memory", &fmlinefree.Spec, fmlinefree.Main},
	{"stop-folder", &fmstopfolder.Spec, fmstopfolder.Main},
	{"sheet", &fmsheet.Spec, fmsheet.Main},
	{"outside", &fmoutside.Spec, fmoutside.Main},
	{"cache", &fmcache.Spec, fmcache.Main},
	{"stats", &fmstats.Spec, fmstats.Main},
	{"health", &fthealth.Spec, fthealth.Main},
	{"timer backup", &ftbackuptimer.Spec, ftbackuptimer.Main},
	{"timer nightly", &fmnightlytimer.Spec, fmnightlytimer.Main},
	{"timer privacy", &ftprivacytimer.Spec, ftprivacytimer.Main},
	{"timer stores", &fmstorestimer.Spec, fmstorestimer.Main},
	{"timer testlab", &fmtestlabtimer.Spec, fmtestlabtimer.Main},
	{"guard", &fmguard.Spec, fmguard.Main},
	{"names", &ftnames.Spec, ftnames.Main},
	// Before "flow", which would otherwise take "walk" for its own action.
	{"flow walk", &ftflowwalk.Spec, ftflowwalk.Main},
	{"flow", &ftflow.Spec, ftflow.Main},
	{"release", &ftrelease.Spec, ftrelease.Main},
	{"ci", &ftci.Spec, ftci.Main},
	{"test", &fttest.Spec, fttest.Main},
	{"codespace", &ftcodespace.Spec, ftcodespace.Main},
	{"cloud", &ftcloud.Spec, ftcloud.Main},
}

// own are ft-axi's actions that set a Mac up. They never were programs of
// their own, so no old name runs them.
var own = []tool{
	{"install", &ftinstall.Spec, func(args []string) { ftinstall.Main(args, oldNames()) }},
	{"permit", &ftpermit.Spec, ftpermit.Main},
}

// late are areas that link old names, so they cannot be in tools: its
// initialization would then depend on itself.
var late = []tool{
	{"timer update", &ftupdate.Spec, func(args []string) { ftupdate.Main(args, oldNames()) }},
}

const description = "Agent tools for a Mac: the simulator lease, browser profiles, Colab GPU jobs, test runs that queue and then move to Colab, timers, a health check of the timers, a daily record backup, cache trimming, reports, app release numbers, CI checks, a private-name check before a push, a GitHub codespace and Claude cloud sessions. Cache trimming also runs on Linux."

func main() {
	name := filepath.Base(os.Args[0])
	if name == simlease.LineProgram {
		fmsim.StandIn(os.Args[1:])
		return
	}
	for _, t := range tools {
		if t.spec.Old != "" && t.spec.Old == name {
			invocation.Set(true, strings.Fields(t.area))
			t.run(os.Args[1:])
			return
		}
	}
	args := os.Args[1:]
	for _, t := range slices.Concat(tools, own, late) {
		words := strings.Fields(t.area)
		if len(args) >= len(words) && slices.Equal(args[:len(words)], words) {
			invocation.Set(false, words)
			t.run(args[len(words):])
			return
		}
	}
	os.Exit(root(args, os.Stdout))
}

// root answers a command line that names no area.
func root(args []string, out io.Writer) int {
	var first string
	if len(args) > 0 {
		first = args[0]
	}
	alone := len(args) == 1
	switch {
	case len(args) == 0:
		fmt.Fprint(out, home())
	case alone && axi.IsVersion(first):
		fmt.Fprintln(out, axi.Version())
	case alone && (first == "-h" || first == "--help" || first == "help"):
		fmt.Fprint(out, usage())
	case alone && first == "skill":
		fmt.Fprint(out, skill())
	case alone && first == "link":
		if err := link(out); err != nil {
			return axi.Fail(out, err)
		}
	case first == "link" || first == "skill":
		return axi.Fail(out, axi.Usagef("unexpected argument %q for `ft-axi %s`", args[1], first).With("usage: ft-axi "+first))
	default:
		var areas []string
		for _, t := range tools {
			areas = append(areas, t.area)
		}
		for _, t := range slices.Concat(own, late) {
			areas = append(areas, t.area)
		}
		return axi.Fail(out, axi.Usagef("unknown command %q for `ft-axi`", strings.Join(args, " ")).
			With("areas: "+strings.Join(areas, ", ")+", link, skill", "Run `ft-axi --help`"))
	}
	return 0
}

// home is what each area holds on this Mac now. It reads nothing elsewhere and
// spends nothing.
func home() string {
	var d toon.Doc
	d.Field("bin", axi.Bin())
	d.Field("description", description)
	for _, t := range slices.Concat(tools, late) {
		if t.spec.Live != nil {
			t.spec.Live(&d)
		}
	}
	var rows [][]any
	for _, t := range slices.Concat(tools, late) {
		rows = append(rows, []any{t.area, oldName(t)})
	}
	d.Table("areas", "0 areas", []string{"area", "old_name"}, rows)
	d.List("help", "Run `ft-axi <area>` for what an area holds and its actions", "Run `ft-axi <area> --help` for its flags")
	return d.String()
}

func usage() string {
	var b strings.Builder
	b.WriteString("Usage: ft-axi <area> [action] [flags]\n       ft-axi link | skill | --version\n       ft-axi install | permit [flags]\n\n" + description + "\n\nAreas, each with the old name that runs it, if it had one:\n")
	for _, t := range slices.Concat(tools, late) {
		fmt.Fprintf(&b, "  %-14s %s\n", t.area, oldName(t))
	}
	b.WriteString(`
ft-axi alone shows what this Mac holds now. ` + "`ft-axi <area> --help`" + ` prints an area's actions.
link makes the old names beside ft-axi links to it. skill prints the skill file.
install builds ft-axi from a checkout, signs it and puts it in ~/.local/bin.
permit makes macOS ask to let the installed ft-axi use the work drive.
Output is TOON. Exit status: 0 done, 1 failed, 2 wrong command line and nothing done.
`)
	return b.String()
}

// skill is the file agents load to use these tools. skills/ft-axi/SKILL.md is
// this output, and a test fails when it is not.
func skill() string {
	var b strings.Builder
	b.WriteString("---\nname: ft-axi\ndescription: \"" + description + " Use it for any of those on a Mac.\"\n---\n\n# ft-axi\n\n")
	b.WriteString("Generated by `ft-axi skill`; do not edit by hand.\n\n")
	b.WriteString("Run `ft-axi` for what this Mac holds now, and `ft-axi <area> --help` for flags.\n")
	b.WriteString("Output is TOON. Exit status: 0 done, 1 failed, 2 wrong command line and nothing done.\n")
	b.WriteString("`colab` jobs and chat, `flow walk clips`, `timer testlab dispatch` and a live `tick` of the nightly or testlab timer spend money or quota or start builds: ask first. A live `tick` of the privacy timer pushes a branch and opens a pull request: ask first.\n")
	b.WriteString("`install --create-certificate` writes to the login keychain and `permit` raises a macOS prompt: ask first.\n")
	for _, t := range slices.Concat(tools, own, late) {
		// The names in the list are the area's, whatever this run was started as.
		b.WriteString("\n## " + t.area + "\n\n" + t.spec.Description + "\n\n" + asArea(t).Reference())
	}
	return b.String()
}

// asArea makes the tool name itself by its area words.
func asArea(t tool) *axi.Tool {
	invocation.Set(false, strings.Fields(t.area))
	return t.spec
}

// link makes each old name in ft-axi's own folder a link to it, replacing the
// program an earlier build left there. Only its own folder, so that no link
// elsewhere points into a checkout that may be deleted.
func link(out io.Writer) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if filepath.Base(exe) != invocation.Program {
		return fmt.Errorf("the old names link to a file called %s, not %s", invocation.Program, filepath.Base(exe))
	}
	dir := filepath.Dir(exe)
	if err := oldnames.Link(dir, invocation.Program, oldNames()); err != nil {
		return err
	}
	var d toon.Doc
	d.Field("linked", fmt.Sprintf("%d old names to %s in %s", len(oldNames()), invocation.Program, axi.Tilde(dir)))
	_, err = io.WriteString(out, d.String())
	return err
}

func oldNames() []string {
	var names []string
	for _, t := range tools {
		if t.spec.Old != "" {
			names = append(names, t.spec.Old)
		}
	}
	return names
}

// oldName is the tool's old name as a list shows it.
func oldName(t tool) string {
	if t.spec.Old == "" {
		return "none"
	}
	return t.spec.Old
}
