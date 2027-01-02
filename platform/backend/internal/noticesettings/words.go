package noticesettings

import (
	"fmt"
	"strings"
)

// Notice is what a copy's words are made from.
type Notice struct {
	Title, Body, Category, Event, Priority string
	// Sender and SenderRole name the person who sent it, where one did.
	Sender, SenderRole string
}

// openToRead stands in for words that stay inside the app: the person signs
// in and reads them there.
const openToRead = "Open Edify to read it."

// Shown is a notice's title and body as a lock screen may show them. A
// message says who sent it and not what it says, unless the person asked for
// previews. Pay, performance, HR matters, loans and any sum of money never
// leave the app, whatever they asked for.
func Shown(n Notice, previews bool) (title, body string) {
	category, event := strings.ToLower(strings.TrimSpace(n.Category)), strings.ToLower(strings.TrimSpace(n.Event))
	kind := KindOf(category, event)
	switch {
	case kind == Messages:
		if previews && !amount.MatchString(n.Title+" "+n.Body) {
			return n.Title, n.Body
		}
		if n.Sender == "" {
			return "New message", "You have received a new message."
		}
		who := n.Sender
		if n.SenderRole != "" {
			who += " | " + n.SenderRole
		}
		return "New message", who + "\nYou have received a new message."
	case private(category, event):
		return "HR update", "You have a private update. " + openToRead
	}
	title, body = n.Title, n.Body
	if amount.MatchString(title) {
		title = kindByKey[kind].Label
	}
	if amount.MatchString(body) || strings.Contains(category, "business") || strings.HasPrefix(event, "bt.") ||
		strings.Contains(event, "loan") || category == "leave" {
		body = openToRead
	}
	return title, body
}

// Private is whether a notice says something about a person that only they
// should read: its words stay out of every copy.
func Private(category, event string) bool {
	return private(strings.ToLower(strings.TrimSpace(category)), strings.ToLower(strings.TrimSpace(event)))
}

// Together is the one notification that stands for count of them, raised at
// once about the same thing.
func Together(n Notice, count int) (title, body string) {
	event := strings.ToLower(strings.TrimSpace(n.Event))
	what := kindByKey[KindOf(n.Category, n.Event)].plural
	next := "Select to review them."
	if words, ok := together[event]; ok {
		what, next = words[0], words[1]
	}
	return fmt.Sprintf("%d new %s", count, what), next
}

// together are the events that come in bulk, in their own words.
var together = map[string][2]string{
	"core_school_assigned":           {"schools assigned", "Select to review and schedule them."},
	"school_ownership_transferred":   {"schools transferred to you", "Select to review them."},
	"project_school_added":           {"project schools", "Select to review and schedule them."},
	"school_visit_scheduled":         {"school visits scheduled", "Select to see them on My Plan."},
	"partner_scheduled_activity":     {"partner activities", "Select to review them."},
	"partner_scheduled_assignment":   {"partner visits scheduled", "Select to review them."},
	"activity_rescheduled":           {"activities rescheduled", "Select to review them."},
	"activity_reminder":              {"activities start tomorrow", "Select to review them."},
	"activity_submitted_for_review":  {"completions to review", "Select to review them."},
	"partner_assignment.replacement": {"assignments", "Select to review and schedule them."},
}
