package toon

import "testing"

// Intent: the tools' stdout is TOON (kunchenguid/axi principle 1), so the
// expected text is typed from the specification's quoting rules (section 7.2).
func TestQuotesWhatWouldReadAsSomethingElse(t *testing.T) {
	var d Doc
	d.Table("rows", "none", []string{"name", "value"}, [][]any{
		{"plain text", 42},
		{"42", "true"},
		{"a,b", "http://127.0.0.1:9253"},
		{"-", " padded"},
		{"say \"hi\"\n", ""},
	})
	d.List("help", "Run `x` now")
	d.Object("sim", func() { d.Field("lease", "none") })
	d.Table("tabs", "0 tabs listed", []string{"id"}, nil)
	want := `rows[5]{name,value}:
  plain text,42
  "42","true"
  "a,b","http://127.0.0.1:9253"
  "-"," padded"
  "say \"hi\"\n",""
help[1]: Run ` + "`x`" + ` now
sim:
  lease: none
tabs: 0 tabs listed
`
	if got := d.String(); got != want {
		t.Errorf("got:\n%swant:\n%s", got, want)
	}
}
