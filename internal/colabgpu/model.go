package colabgpu

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/kayis-rahman/ft-axi/internal/settings"
)

// The setup cell's lines that the settings' model replaces.
const (
	valuesMark = "# FT_AXI_MODEL\n"
	buildsMark = "  # FT_AXI_BUILDS\n"
)

var errNoModel = errors.New("chat has no model: name one under \"chat\" in the settings file")

// setupNotebook writes the settings' model into the setup cell.
func setupNotebook(raw []byte, model *settings.Chat) ([]byte, error) {
	if model == nil {
		return nil, errNoModel
	}
	var notebook map[string]any
	if err := json.Unmarshal(raw, &notebook); err != nil {
		return nil, err
	}
	cells, _ := notebook["cells"].([]any)
	if len(cells) == 0 {
		return nil, errors.New("the setup notebook has no cell")
	}
	cell, _ := cells[0].(map[string]any)
	source, _ := cell["source"].([]any)
	var script strings.Builder
	for _, line := range source {
		s, _ := line.(string)
		script.WriteString(s)
	}
	text := script.String()
	if !strings.Contains(text, valuesMark) || !strings.Contains(text, buildsMark) {
		return nil, errors.New("the setup notebook has no place for the model")
	}
	values := fmt.Sprintf("loaded_mib=%d\nserver_args=(%s)\n", model.LoadedMiB, words(model.ServerArgs))
	text = strings.Replace(text, valuesMark, values, 1)
	text = strings.Replace(text, buildsMark, builds(model.Builds), 1)
	cell["source"] = strings.SplitAfter(text, "\n")
	return json.Marshal(notebook)
}

// builds is the bash that picks the largest build the GPU's memory allows. The
// settings hold one with no minimum, which is the last branch.
func builds(all []settings.Build) string {
	sorted := slices.Clone(all)
	slices.SortStableFunc(sorted, func(a, b settings.Build) int { return cmp.Compare(b.MinGPUMiB, a.MinGPUMiB) })
	var b strings.Builder
	for i, build := range sorted {
		assign := fmt.Sprintf("ctx=%d files=(%s)", build.Context, words(build.Files))
		switch {
		case len(sorted) == 1:
			fmt.Fprintf(&b, "  %s\n", assign)
		case i == len(sorted)-1:
			fmt.Fprintf(&b, "  else %s\n  fi\n", assign)
		default:
			keyword := "elif"
			if i == 0 {
				keyword = "if"
			}
			fmt.Fprintf(&b, "  %s [ \"$total\" -ge %d ]; then %s\n", keyword, build.MinGPUMiB, assign)
		}
	}
	return b.String()
}

// words quotes each value as one bash word.
func words(values []string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
}
