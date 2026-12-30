// Command claude stands in for Claude Code 2.1.358. It prints what the folder
// $STANDIN holds of the real program's answers, and records how it was asked
// for a session.
package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
)

func main() {
	dir := os.Getenv("STANDIN")
	answer := "created.txt"
	if slices.Equal(os.Args[1:], []string{"-p", "/usage"}) {
		answer = "usage.txt"
	} else {
		// The real program refuses to create a session without a terminal.
		if info, err := os.Stdout.Stat(); err != nil || info.Mode()&os.ModeCharDevice == 0 {
			fmt.Println("Error: --cloud cannot be combined with --print.")
			os.Exit(1)
		}
		cwd, err := os.Getwd()
		if err != nil {
			panic(err)
		}
		asked := cwd + "\n" + os.Getenv("CLAUDE_CODE_SANDBOXED") + "\n" + strings.Join(os.Args[1:], "\n")
		if err := os.WriteFile(dir+"/asked", []byte(asked), 0o600); err != nil {
			panic(err)
		}
	}
	data, err := os.ReadFile(dir + "/" + answer)
	if err != nil {
		panic(err)
	}
	fmt.Print(string(data))
}
