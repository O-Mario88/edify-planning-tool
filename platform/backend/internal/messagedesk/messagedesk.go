// Package messagedesk sends messages: a new one about a record, a reply, a
// draft kept for later and the files that go with them
// (message_views.message_compose_view and thread_reply_action). Who may write
// to whom about what is internal/messaging's; the rows are written by the
// functions of deploy/db/messaging_roles.sql.
package messagedesk

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/evidence"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/messaging"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/peopledirectory"
)

const (
	home        = "/messages"
	compose     = home + "/new"
	messageKind = "Message"
	filesHelp   = "Up to 5 files."
)

// Service keeps the files messages carry.
type Service struct{ Files desk.Files }

// Routes are the package's drawers and saves.
func (s *Service) Routes() []desk.Route {
	return []desk.Route{
		{Path: compose, Gate: home, Drawer: composeDrawer, Save: s.send},
		{Path: compose + `/drafts/([^/]+)/delete`, Gate: home, Save: dropDraft,
			Drawer: desk.Confirm("Delete the draft", "", "The draft is removed. Nothing was sent.", "Delete draft")},
		{Path: home + `/thread/([^/]+)/reply`, Gate: home, Drawer: replyDrawer, Save: s.reply},
	}
}

func composer(c *desk.Call) *messaging.Composer { return messaging.NewComposer(c.Q, c.Person, c.Now) }

// said is messaging's own refusal as the drawer's.
func said(err error) error {
	var r *messaging.Refusal
	if errors.As(err, &r) {
		return desk.Refuse("%s", r.Message)
	}
	return err
}

// ── A new message ──────────────────────────────────────────────────────────

// begun is what the form opens with: a draft, a conversation passed on, or
// the record (and person) a link names.
func begun(c *desk.Call, w *messaging.Composer) (messaging.Draft, error) {
	d := messaging.Draft{ContextType: c.Query.Get("context_type"), ContextID: c.Query.Get("context_id")}
	if to := c.Query.Get("to"); to != "" {
		d.To = []string{to}
	}
	if id := c.Query.Get("draft"); id != "" {
		drafts, err := w.Drafts(c)
		if err != nil {
			return d, err
		}
		at := slices.IndexFunc(drafts, func(k messaging.Draft) bool { return k.ID == id })
		if at < 0 {
			return d, desk.Refuse("That draft is no longer kept.")
		}
		return drafts[at], nil
	}
	if id := c.Query.Get("forward"); id != "" {
		t, err := w.Thread(c, id)
		if err != nil {
			return d, said(err)
		}
		first, err := w.Opening(c, id)
		if err != nil {
			return d, err
		}
		d.ContextType, d.ContextID, d.Subject = t.ContextType, t.ContextID, "Fwd: "+t.Subject
		if first != "" {
			d.Body = "\n\n--- Forwarded message ---\n" + first
		}
	}
	return d, nil
}

func composeDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	w := composer(c)
	d, err := begun(c, w)
	if err != nil {
		return nil, err
	}
	kind := messaging.TypeLabel(d.ContextType)
	if kind == "" {
		return nil, desk.Refuse("Choose what the message is about first.")
	}
	items := []*desk.Item{desk.Field(&desk.F{Name: "context_type", Kind: "hidden", Value: d.ContextType}),
		desk.Field(&desk.F{Name: "draft_id", Kind: "hidden", Value: d.ID})}
	subtitle := kind
	switch {
	case d.ContextID != "":
		may, err := w.MayWriteAbout(c, d.ContextType, d.ContextID)
		if err != nil {
			return nil, err
		}
		if !may {
			return nil, desk.Refuse("You cannot message about a record you cannot access.")
		}
		label, err := w.Label(c, d.ContextType, d.ContextID)
		if err != nil {
			return nil, err
		}
		subtitle = kind + " · " + label
		items = append(items, desk.Field(&desk.F{Name: "context_id", Kind: "hidden", Value: d.ContextID}))
	case messaging.NamesOwnRecord(d.ContextType):
		items = append(items, desk.Field(&desk.F{Name: "context_id", Label: "What it is about", Kind: "text", Required: true, MaxLength: new(int32(64)),
			Help: "A page, a request or a reference the other person will know."}))
	default:
		return nil, desk.Refuse("Choose what the message is about first.")
	}
	people, err := w.People(c)
	if err != nil {
		return nil, err
	}
	if len(people) == 0 {
		return nil, desk.Refuse("There is nobody your role can write to yet.")
	}
	near, err := w.Suggested(c, d.ContextType, d.ContextID)
	if err != nil {
		return nil, err
	}
	options := recipients(people, near)
	to, cc := desk.Checks("recipient_ids", "To", d.To, options), desk.Checks("cc_ids", "Copy to", d.CC, options)
	to.GetField().Required = true
	categories := desk.Choices{}
	for _, k := range w.Categories() {
		categories = append(categories, [2]string{k, k})
	}
	items = append(items, to, cc, desk.Select("category", "Category", d.Category, false, categories.Options("No category")),
		desk.Field(&desk.F{Name: "subject", Label: "Subject", Kind: "text", Value: d.Subject, Required: true, MaxLength: new(int32(messaging.MaxSubject))}),
		desk.Area("body", "Message", d.Body, true, messaging.MaxBody, "Write your message…"))
	if d.ContextID != "" {
		more, err := w.Records(c, d.ContextType, "")
		if err != nil {
			return nil, err
		}
		also := desk.Choices{}
		for _, r := range more {
			if r.ID != d.ContextID {
				also = append(also, [2]string{r.ID, strings.Trim(r.Title+" · "+r.Meta, " ·")})
			}
		}
		if len(also) > 0 {
			items = append(items, desk.Checks("linked_ids", "Also about", nil, also.Options("")))
		}
	}
	items = append(items, attachField(), desk.Tick("save_draft", "Keep this as a draft, do not send it yet", false, ""))
	return desk.Form("New message", subtitle, "Send message", items...), nil
}

func attachField() *desk.Item {
	return desk.Field(&desk.F{Name: "attachments", Label: "Files", Kind: "file", FilePurpose: "files", Help: filesHelp})
}

// recipients are people as choices: those the record points to first.
func recipients(people []messaging.Person, near []string) []*screensv1.DrawerOption {
	rank := func(p messaging.Person) int {
		if at := slices.Index(near, p.ID); at >= 0 {
			return at
		}
		return len(near)
	}
	list := slices.Clone(people)
	slices.SortStableFunc(list, func(a, b messaging.Person) int { return rank(a) - rank(b) })
	out := make([]*screensv1.DrawerOption, 0, len(list))
	for _, p := range list {
		detail := p.Place
		if slices.Contains(near, p.ID) {
			detail = strings.Trim("Suggested for this record · "+p.Place, " ·")
		}
		out = append(out, &screensv1.DrawerOption{Value: p.ID, Label: p.Name + " (" + peopledirectory.RoleLabel(p.Role) + ")", Detail: detail})
	}
	return out
}

func (s *Service) send(c *desk.Call) (desk.Answer, error) {
	none, v := desk.Answer{}, c.Values
	o := messaging.Outgoing{To: v.List("recipient_ids"), CC: v.List("cc_ids"), Subject: v.Text("subject"), Body: v.Text("body"), Category: v.Text("category"),
		ContextType: v.Text("context_type"), ContextID: v.Text("context_id")}
	draft := v.Text("draft_id")
	if v.On("save_draft") {
		return keepDraft(c, o, draft)
	}
	files := v.List("attachments")
	if err := few(files); err != nil {
		return none, err
	}
	if err := composer(c).Check(c, &o, v.List("linked_ids")); err != nil {
		return none, said(err)
	}
	linked, err := json.Marshal(o.Linked)
	if err != nil {
		return none, err
	}
	id, priority, thread := cuid.New(), messaging.PriorityOf(o.Category), ""
	if _, err := c.One(`SELECT gateway_messaging.start_thread($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13::jsonb, $14)`,
		[]any{cuid.New(), id, c.Person.UserID, o.To, o.CC, o.Subject, o.Body, o.Category, priority, o.ContextType, o.ContextID,
			clip(o.Context, 255), string(linked), c.Now}, &thread); err != nil {
		return none, err
	}
	if err := s.attach(c, id, files); err != nil {
		return none, err
	}
	if draft != "" {
		if _, err := c.Exec(`SELECT gateway_messaging.drop_draft($1, $2)`, draft, c.Person.UserID); err != nil {
			return none, err
		}
	}
	tell(c, id, o.Body, priority, append(slices.Clone(o.To), o.CC...))
	return desk.Answer{Message: "Message sent.", Redirect: threadLink(thread)}, nil
}

func threadLink(id string) string { return home + "?thread=" + url.QueryEscape(id) }

// tell surfaces the message in each recipient's bell
// (services._notify_recipient), which never holds the message back.
func tell(c *desk.Call, id, body, priority string, people []string) {
	name := c.Person.Name
	if name == "" {
		name = "Edify Workflow"
	}
	for _, p := range people {
		if err := c.Try(func() error {
			return c.Notify(id, activities.Notice{Title: "New message from " + name, Body: messaging.Preview(body), Event: "message", Category: "messages",
				ContextType: messageKind, Priority: priority}, activities.NoticeTo{UserID: p, Route: home + "/" + id, Label: "Open Chat"})
		}); err != nil {
			c.Logger().WarnContext(c, "a message's notice was not sent", "message", id, "error", err.Error())
		}
	}
}

// ── Drafts ─────────────────────────────────────────────────────────────────

func keepDraft(c *desk.Call, o messaging.Outgoing, id string) (desk.Answer, error) {
	none := desk.Answer{}
	if messaging.TypeLabel(o.ContextType) == "" {
		return none, desk.Refuse("Choose what the message is about first.")
	}
	if len([]rune(o.Subject)) > messaging.MaxSubject || len([]rune(o.Body)) > messaging.MaxBody {
		return none, desk.Refuse("The draft is too long to keep. Shorten the subject or the message.")
	}
	if len(c.Values.List("attachments")) > 0 {
		return none, desk.Refuse("A draft keeps the words, not the files. Take the files out, or send the message now.")
	}
	if id != "" {
		drafts, err := composer(c).Drafts(c)
		if err != nil {
			return none, err
		}
		if !slices.ContainsFunc(drafts, func(d messaging.Draft) bool { return d.ID == id }) {
			id = ""
		}
	}
	if id == "" {
		id = cuid.New()
	}
	to, err := json.Marshal(append([]string{}, o.To...))
	if err != nil {
		return none, err
	}
	cc, err := json.Marshal(append([]string{}, o.CC...))
	if err != nil {
		return none, err
	}
	if _, err := c.Exec(`SELECT gateway_messaging.save_draft($1, $2, $3, $4, $5, $6, $7::jsonb, $8::jsonb, $9, $10)`,
		id, c.Person.UserID, o.Subject, o.Category, o.ContextType, o.ContextID, string(to), string(cc), o.Body, c.Now); err != nil {
		return none, err
	}
	return desk.Answer{Message: "Draft saved.", Redirect: home + "?compose=1"}, nil
}

func dropDraft(c *desk.Call) (desk.Answer, error) {
	var gone bool
	if _, err := c.One(`SELECT gateway_messaging.drop_draft($1, $2)`, []any{c.Args[0], c.Person.UserID}, &gone); err != nil {
		return desk.Answer{}, err
	}
	if !gone {
		return desk.Answer{}, desk.Refuse("That draft is no longer kept.")
	}
	return desk.Answer{Message: "Draft deleted.", Redirect: home + "?compose=1"}, nil
}

// ── Replying ───────────────────────────────────────────────────────────────

func replyDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	t, err := composer(c).Thread(c, c.Args[0])
	if err != nil {
		return nil, said(err)
	}
	return desk.Form("Reply", t.Subject, "Send reply", desk.Area("body", "Message", "", true, messaging.MaxBody, "Write your reply…"), attachField()), nil
}

func (s *Service) reply(c *desk.Call) (desk.Answer, error) {
	none, body, files := desk.Answer{}, c.Values.Text("body"), c.Values.List("attachments")
	if err := few(files); err != nil {
		return none, err
	}
	t, err := composer(c).Thread(c, c.Args[0])
	if err != nil {
		return none, said(err)
	}
	switch {
	case body == "":
		return none, desk.Refuse("Reply message is required.")
	case len([]rune(body)) > messaging.MaxBody:
		return none, desk.Refuse("Reply cannot exceed 50,000 characters.")
	}
	id := cuid.New()
	var others []string
	if _, err := c.One(`SELECT gateway_messaging.send_reply($1, $2, $3, $4, $5)`, []any{t.ID, id, c.Person.UserID, body, c.Now}, &others); err != nil {
		if strings.Contains(err.Error(), "READONLY:") {
			return none, desk.Refuse("This system conversation is read-only.")
		}
		return none, err
	}
	if err := s.attach(c, id, files); err != nil {
		return none, err
	}
	tell(c, id, body, "normal", others)
	return desk.Answer{Message: "Reply sent.", Redirect: threadLink(t.ID)}, nil
}

// ── Files ──────────────────────────────────────────────────────────────────

func few(files []string) error {
	if len(files) > messaging.MaxFiles {
		return desk.Refuse("You can attach up to %d files per message.", messaging.MaxFiles)
	}
	return nil
}

// attach moves the sent files into the messages' own store and lists them
// under the message just written.
func (s *Service) attach(c *desk.Call, message string, staged []string) error {
	for _, id := range staged {
		file, err := evidence.Take(c, c.Tx(), id, c.Person.UserID, c.Now)
		var gone *evidence.Refusal
		if errors.As(err, &gone) {
			return desk.Refuse("%s", gone.Message)
		}
		if err != nil {
			return err
		}
		if err := desk.KeepFile(c, s.Files, evidence.Namespace, messaging.FilesNamespace, file.Stored, file.MIME); err != nil {
			return err
		}
		if _, err := c.Exec(`SELECT gateway_messaging.attach($1, $2, $3, $4, $5, $6, $7, $8)`, cuid.New(), message, c.Person.UserID,
			messaging.FilesNamespace+"/"+file.Stored, clip(file.Name, 255), clip(file.MIME, 64), file.Size, c.Now); err != nil {
			return fmt.Errorf("messagedesk: listing a file: %w", err)
		}
	}
	return nil
}

func clip(s string, most int) string {
	if r := []rune(s); len(r) > most {
		return string(r[:most])
	}
	return s
}
