// Intent (the task's goal): on battery, ring audibly and notify at 15% and once
// more at 12%, before 10%; stay quiet on the charger.
package fmbattery

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// onBattery is a real `pmset -g batt` reading from a MacBook Pro, at another
// percentage.
func onBattery(t *testing.T, percent int) string {
	t.Helper()
	data, err := os.ReadFile("testdata/pmset-battery.txt")
	if err != nil {
		t.Fatal(err)
	}
	return percentage.ReplaceAllString(string(data), strconv.Itoa(percent)+"%")
}

// charging is what the same command prints on the charger.
const charging = "Now drawing from 'AC Power'\n -InternalBattery-0 (id=26542179)\t14%; charging; 1:58 remaining present: true\n"

type computer struct {
	mac
	text  string
	ran   [][]string
	fails string
	// private is what `gh-axi api repos/OWNER/NAME --jq .private` prints.
	private string
}

func newComputer(t *testing.T) *computer {
	c := &computer{private: "true"}
	c.mac = mac{
		state:   filepath.Join(t.TempDir(), "state", "battery.json"),
		target:  filepath.Join(t.TempDir(), "battery.json"),
		battery: func() (string, error) { return c.text, nil },
		run: func(name string, args ...string) (string, error) {
			c.ran = append(c.ran, append([]string{name}, args...))
			if name == c.fails {
				return "", errors.New("failed")
			}
			if name == "gh-axi" && args[0] == "api" {
				return c.private + "\n", nil
			}
			return "", nil
		},
	}
	return c
}

// tick runs the launch job's action on a reading and gives the messages it
// notified, checking each came with the sound.
func (c *computer) tick(t *testing.T, text string) []string {
	t.Helper()
	c.text, c.ran = text, nil
	var out bytes.Buffer
	if code := run([]string{"tick"}, c.mac, &out); code != 0 {
		t.Fatalf("tick exited %d: %s", code, out.String())
	}
	var said []string
	for i, ran := range c.ran {
		if ran[0] != "/usr/bin/osascript" {
			continue
		}
		if i+1 == len(c.ran) || !slices.Equal(c.ran[i+1], []string{"/usr/bin/afplay", "/System/Library/Sounds/Sosumi.aiff"}) {
			t.Fatalf("ran %q, want a notification then the sound", c.ran)
		}
		said = append(said, ran[len(ran)-1])
	}
	return said
}

func TestADischargeRingsAt15AndOnceMoreAt12(t *testing.T) {
	c := newComputer(t)
	var rang []string
	for percent := 63; percent >= 1; percent-- {
		for range 2 { // two reads at each percentage
			rang = append(rang, c.tick(t, onBattery(t, percent))...)
		}
	}
	want := []string{"Battery at 15%. Plug in the charger.", "Battery at 12%. Plug in the charger."}
	if !slices.Equal(rang, want) {
		t.Errorf("rang %q, want %q", rang, want)
	}
}

func TestTheChargerIsQuietAndArmsBothAgain(t *testing.T) {
	c := newComputer(t)
	c.tick(t, onBattery(t, 12))
	if got := c.tick(t, charging); got != nil {
		t.Errorf("rang on the charger: %q", got)
	}
	if got := c.tick(t, onBattery(t, 14)); len(got) != 1 {
		t.Errorf("after charging, at 14%% rang %q, want once", got)
	}
}

// A Mac that slept through its charge never read the charger.
func TestAChargeNoReadSawArmsAgain(t *testing.T) {
	c := newComputer(t)
	c.tick(t, onBattery(t, 11))
	if got := c.tick(t, onBattery(t, 12)); got != nil {
		t.Errorf("a one percent rise rang again: %q", got)
	}
	if got := c.tick(t, onBattery(t, 14)); len(got) != 1 {
		t.Errorf("after a rise to 14%% rang %q, want once", got)
	}
}

func TestWakingBelowBothRingsOnce(t *testing.T) {
	c := newComputer(t)
	if got := c.tick(t, onBattery(t, 9)); len(got) != 1 {
		t.Errorf("rang %q, want once", got)
	}
	if got := c.tick(t, onBattery(t, 8)); got != nil {
		t.Errorf("rang again: %q", got)
	}
}

func TestAFailedSoundIsTriedAgain(t *testing.T) {
	c := newComputer(t)
	c.fails, c.text = "/usr/bin/afplay", onBattery(t, 15)
	if code := run([]string{"tick"}, c.mac, &bytes.Buffer{}); code != 1 {
		t.Errorf("a silent alert exited %d, want 1", code)
	}
	c.fails = ""
	if got := c.tick(t, c.text); len(got) != 1 {
		t.Errorf("the next tick rang %q, want once", got)
	}
}

func TestADryRunRingsAndKeepsNothing(t *testing.T) {
	c := newComputer(t)
	c.text = onBattery(t, 15)
	var out bytes.Buffer
	if code := run([]string{"tick", "--dry-run"}, c.mac, &out); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	if !strings.Contains(out.String(), "would ring for 15%") || c.ran != nil {
		t.Errorf("said %q, ran %q", out.String(), c.ran)
	}
	if code := run([]string{"tick", "-dry-run"}, c.mac, &out); code != 2 || c.ran != nil {
		t.Errorf("a near miss of --dry-run exited %d and ran %q", code, c.ran)
	}
	if got := c.tick(t, c.text); len(got) != 1 {
		t.Errorf("after a dry run rang %q, want once", got)
	}
}
