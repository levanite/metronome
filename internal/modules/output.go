package modules

import "strings"

// outputSection is one marker-delimited chunk of remote script output.
type outputSection struct {
	header string
	body   string
}

// splitOutput splits remote output on lines accepted by isMarker. Text before
// the first marker is ignored and bodies keep their trailing newlines.
func splitOutput(raw string, isMarker func(string) bool) []outputSection {
	out := []outputSection{}
	var cur *outputSection
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if isMarker(trimmed) {
			out = append(out, outputSection{header: trimmed})
			cur = &out[len(out)-1]
			continue
		}
		if cur != nil {
			cur.body += line + "\n"
		}
	}
	return out
}
