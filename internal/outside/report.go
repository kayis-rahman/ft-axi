package outside

// Change is one thing that differs from the last check. Was is empty for a
// wait read for the first time and for a failed run behind the newest one.
type Change struct{ Name, Now, Was string }

// Unread is a wait that could not be read.
type Unread struct{ Name, Why string }

// Report is what one check found.
type Report struct {
	Waits   int
	Changes []Change
	Unread  []Unread
}
