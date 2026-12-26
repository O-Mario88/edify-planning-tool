package helpcenter

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Section is one part of an article's content.
type Section = section

// Words writes an article's sections as the editor shows them: a line that
// starts with "# " is a heading, one that starts with "- " a list item, and
// any other line the section's words.
func Words(content []Section) string {
	var b strings.Builder
	for i, s := range content {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString("# " + s.Heading + "\n")
		if s.Body != "" {
			b.WriteString(s.Body + "\n")
		}
		for _, item := range s.Items {
			b.WriteString("- " + item + "\n")
		}
	}
	return b.String()
}

// Read reads the editor's words back into sections. A list in the existing
// application's own form (JSON) is read as it is. The error says what to
// change.
func Read(words string) ([]Section, error) {
	words = strings.TrimSpace(strings.ReplaceAll(words, "\r\n", "\n"))
	out := []Section{}
	if strings.HasPrefix(words, "[") {
		if err := json.Unmarshal([]byte(words), &out); err != nil {
			return nil, fmt.Errorf("The article could not be read. Start each section with a line such as “# Before you begin”.")
		}
	} else {
		for _, line := range strings.Split(words, "\n") {
			line = strings.TrimRight(line, " \t")
			switch {
			case strings.HasPrefix(line, "#"):
				out = append(out, Section{Heading: strings.TrimSpace(strings.TrimLeft(line, "#"))})
				continue
			case strings.TrimSpace(line) == "" && len(out) == 0:
				continue
			case len(out) == 0:
				return nil, fmt.Errorf("Start the article with a heading: a line such as “# Before you begin”.")
			}
			s := &out[len(out)-1]
			if item, ok := strings.CutPrefix(line, "- "); ok {
				s.Items = append(s.Items, strings.TrimSpace(item))
			} else {
				s.Body += line + "\n"
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("Write at least one section: a line such as “# Before you begin”, then its words.")
	}
	for i := range out {
		out[i].Heading, out[i].Body = strings.TrimSpace(out[i].Heading), strings.TrimSpace(out[i].Body)
		if out[i].Heading == "" {
			return nil, fmt.Errorf("Each section needs a heading after its “#”.")
		}
		if out[i].Items == nil {
			out[i].Items = []string{}
		}
	}
	return out, nil
}

// SearchText is HelpArticle.rebuild_search_document: what a search reads.
func SearchText(title, summary, feature, workflow string, keywords []string, content []Section) string {
	parts := append([]string{title, summary, feature, workflow}, keywords...)
	for _, s := range content {
		parts = append(append(parts, s.Heading, s.Body), s.Items...)
	}
	kept := parts[:0]
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, "\n")
}
