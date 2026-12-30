// The intent under test: a note file may carry a change note beside the player
// note, instead of the parser refusing that field. The schema is the one
// an app's note files use, and the change note is one line like the player
// note.
package release

import (
	"strings"
	"testing"
)

func TestParseNoteAcceptsAChangeNoteBesideThePlayerNote(t *testing.T) {
	got, err := parseNote([]byte(`{"kind": "fix", "epic": "Levels", "note": "The bridge in the third world no longer drops you.", "change": "Stop the bridge dropping players on the third world."}`))
	if err != nil {
		t.Fatalf("a player note with a change note was refused: %v", err)
	}
	want := Note{
		Kind:   "fix",
		Epic:   "Levels",
		Note:   "The bridge in the third world no longer drops you.",
		Change: "Stop the bridge dropping players on the third world.",
	}
	if got != want {
		t.Errorf("parsed %+v, want %+v", got, want)
	}

	got, err = parseNote([]byte(`{"none": "Only the build scripts changed.", "change": "Build from one script."}`))
	if err != nil {
		t.Fatalf("a none note with a change note was refused: %v", err)
	}
	if want := (Note{None: "Only the build scripts changed.", Change: "Build from one script."}); got != want {
		t.Errorf("parsed %+v, want %+v", got, want)
	}
}

func TestParseNoteRefusesAChangeNoteThatIsNotOneLine(t *testing.T) {
	_, err := parseNote([]byte(`{"kind": "fix", "epic": "Levels", "note": "The bridge holds.", "change": "First line.\nSecond line."}`))
	if err == nil || !strings.Contains(err.Error(), "a change note is one line") {
		t.Errorf("got %v, want a one-line error for the change note", err)
	}
}

func TestParseNoteStillRefusesAnUnknownFieldAndAChangeNoteAlone(t *testing.T) {
	if _, err := parseNote([]byte(`{"kind": "fix", "epic": "Levels", "note": "The bridge holds.", "other": "x"}`)); err == nil {
		t.Error("an unknown field was accepted")
	}
	if _, err := parseNote([]byte(`{"change": "Stop the bridge dropping players."}`)); err == nil {
		t.Error("a file with only a change note was accepted")
	}
}
