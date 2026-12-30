package cloud

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"github.com/creack/pty"
)

// runTerminal runs cmd on a pseudo-terminal and returns what it printed, with
// terminal escapes removed, and its exit error. Claude Code refuses to create a
// cloud session without a terminal.
func runTerminal(cmd *exec.Cmd) (string, error) {
	term, tty, err := pty.Open()
	if err != nil {
		return "", fmt.Errorf("claude: %w", err)
	}
	if err := pty.Setsize(term, &pty.Winsize{Rows: 100, Cols: 1000}); err != nil {
		_ = term.Close()
		_ = tty.Close()
		return "", fmt.Errorf("claude: %w", err)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	// As pty.StartWithSize does, give the program the terminal as its controlling
	// one, which Claude Code requires before it creates a session.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		_ = term.Close()
		_ = tty.Close()
		return "", fmt.Errorf("claude: %w", err)
	}
	fd := int(term.Fd())
	if err := syscall.SetNonblock(fd, true); err != nil {
		_ = tty.Close()
		_ = term.Close()
		_ = cmd.Wait()
		return "", fmt.Errorf("claude: %w", err)
	}
	exited, wake, err := os.Pipe()
	if err != nil {
		_ = tty.Close()
		_ = term.Close()
		_ = cmd.Wait()
		return "", fmt.Errorf("claude: %w", err)
	}
	exitFD := int(exited.Fd())
	waited := make(chan error, 1)
	go func() {
		waited <- cmd.Wait()
		_ = wake.Close()
	}()
	var out bytes.Buffer
	buf := make([]byte, 32*1024)
	var readErr error
	childGone := false
	for {
		// Read everything the terminal has buffered. The slave stays open in
		// this process until the master is drained: on macOS, closing a
		// terminal's last slave before the master has read drops its buffered
		// output, which loses the answer of a program that exits at once.
		for {
			n, err := syscall.Read(fd, buf)
			if err == syscall.EINTR {
				continue
			}
			if err == syscall.EAGAIN || err == syscall.EWOULDBLOCK {
				break
			}
			if err != nil {
				readErr = err
				break
			}
			if n == 0 {
				break
			}
			out.Write(buf[:n])
		}
		if readErr != nil || childGone {
			break
		}
		ready, err := selectReadable(fd, exitFD)
		if err != nil {
			readErr = err
			break
		}
		if ready[1] {
			childGone = true
		}
	}
	_ = exited.Close()
	_ = tty.Close()
	_ = term.Close()
	if readErr != nil {
		_ = cmd.Process.Kill()
		<-waited
		return "", fmt.Errorf("claude: %w", readErr)
	}
	waitErr := <-waited
	return strings.TrimSpace(reEscape.ReplaceAllString(out.String(), "")), waitErr
}
