package fmbattery

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/kayis-rahman/ft-axi/internal/toon"
)

// target is the issue each warning is also commented on, so that something
// watching the repository can carry it off this Mac. It has its own file, not a
// settings section: settings refuse an unknown key, so a section here would
// stop every ft-axi built before this one.
type target struct {
	Repo  string `json:"repo"`
	Issue int    `json:"issue"`
}

var (
	errNoTarget = errors.New("no report issue is set (docs/battery-timer.md)")
	repoName    = regexp.MustCompile(`^[\w.-]+/[\w.-]+$`)
)

func (m mac) reportTo() (target, error) {
	var t target
	data, err := os.ReadFile(m.target)
	if errors.Is(err, fs.ErrNotExist) {
		return t, errNoTarget
	}
	if err != nil {
		return t, err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&t); err != nil {
		return t, fmt.Errorf("%s: %w", m.target, err)
	}
	if !repoName.MatchString(t.Repo) || t.Issue < 1 {
		return t, fmt.Errorf("%s needs repo as owner/name and an issue number", m.target)
	}
	return t, nil
}

func warning(percent int) string {
	return fmt.Sprintf("Battery at %d%%. Plug in the charger.", percent)
}

// post comments on the report issue, only while its repository is private.
func (m mac) post(comment string) error {
	t, err := m.reportTo()
	if err != nil {
		return err
	}
	private, err := m.run("gh-axi", "api", "repos/"+t.Repo, "--full", "--jq", ".private")
	if err != nil {
		return err
	}
	// Some gh-axi releases wrap what jq printed in an api_response block.
	answer := strings.TrimSpace(strings.TrimPrefix(private, "api_response:\n  body: "))
	answer, _, _ = strings.Cut(answer, "\n")
	if strings.Trim(answer, `"`) != "true" {
		return fmt.Errorf("not commenting: %s is not private", t.Repo)
	}
	_, err = m.run("gh-axi", "issue", "comment", strconv.Itoa(t.Issue), "-R", t.Repo, "--body", comment)
	return err
}

func (m mac) reportTest(out io.Writer) error {
	if err := m.post("TEST, not a real warning: the battery alert can post here."); err != nil {
		return err
	}
	var d toon.Doc
	d.Field("report_test", "commented")
	_, err := io.WriteString(out, d.String())
	return err
}
