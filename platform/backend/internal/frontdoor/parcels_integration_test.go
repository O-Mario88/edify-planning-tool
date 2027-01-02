//go:build integration

package frontdoor

import (
	"strings"
	"testing"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

// The door passes shared work between two copies: each reads only its own,
// under its own name, and nothing that could name somebody is taken.
func TestSharedWorkPassesThroughTheDoor(t *testing.T) {
	w := newWorld(t)
	const at = "/internal/door/parcels"
	send := func(key, to, kind, id, body string) reply {
		return w.do("PUT", at, `{"parcels":[{"kind":"`+kind+`","id":"`+id+`","to":"`+to+`","body":`+body+`}]}`, keyed(key))
	}
	const counts = `{"invited":3,"came":2}`
	w.want("a country without Edify", send(ugandaKey, "ZZ", "meeting_counts", "m1", counts), 200, "This country does not have Edify yet.")
	if err := w.store.Register(t.Context(), homecountry.Settings{Code: "ZZ", Name: "Zedland", Currency: "ZZD", TimeZone: "Africa/Lusaka", DialCode: "999",
		Bounds: homecountry.Bounds{MinLat: -18, MaxLat: -8, MinLng: 22, MaxLng: 33}}, aCopy(t, "zz-gateway"), aCopy(t, "zz-web"), zedKey); err != nil {
		t.Fatal(err)
	}
	w.want("nobody's key", send("no-such-key-no-such-key-no-such-key-no", "ZZ", "meeting_counts", "m1", counts), 404)
	w.want("a field that names somebody", send(ugandaKey, "ZZ", "meeting_counts", "m1", `{"invited":3,"name":"Ada"}`), 200, "cannot be sent")
	w.want("a kind there is none of", send(ugandaKey, "ZZ", "teacher", "m1", counts), 200, "cannot be sent")
	w.want("to itself", send(ugandaKey, "UG", "meeting_counts", "m1", counts), 200, "cannot be sent")
	w.want("a sender it is not", w.do("PUT", at, `{"parcels":[{"kind":"meeting_counts","id":"m1","to":"ZZ","from":"KE","body":`+counts+`}]}`, keyed(ugandaKey)), 200, `"refused":[]`)

	w.want("what Zedland has waiting", w.do("GET", at, "", keyed(zedKey)), 200, `"from":"UG"`, `"invited":3`)
	if r := w.do("GET", at, "", keyed(ugandaKey)); strings.Contains(r.body, "m1") {
		t.Errorf("Uganda reads Zedland's: %s", r.body)
	}
	seq := func() string {
		_, rest, _ := strings.Cut(w.do("GET", at, "", keyed(zedKey)).body, `"seq":`)
		n, _, _ := strings.Cut(rest, ",")
		return n
	}
	first := seq()
	said := func(n, problem string) reply {
		return w.do("PUT", at+"/taken", `{"receipts":[{"kind":"meeting_counts","id":"m1","from":"UG","seq":`+n+`,"taken":true,"problem":"`+problem+`"}]}`, keyed(zedKey))
	}
	w.want("it could not be saved", said(first, "Not in a region yet."), 200)
	w.want("the sender hears why", w.do("GET", at+"/meeting_counts/sent", "", keyed(ugandaKey)), 200, `"taken":false`, "Not in a region yet.")
	w.want("it waits still", w.do("GET", at, "", keyed(zedKey)), 200, "m1")
	w.want("it is taken", said(first, ""), 200)
	w.want("the sender hears", w.do("GET", at+"/meeting_counts/sent", "", keyed(ugandaKey)), 200, `"taken":true`)

	// The same again is not passed on; a change is, and an old receipt does
	// not settle it.
	w.want("the same", send(ugandaKey, "ZZ", "meeting_counts", "m1", counts), 200)
	if n := seq(); n != "" {
		t.Errorf("what has not changed was passed on again as %s", n)
	}
	w.want("a change", send(ugandaKey, "ZZ", "meeting_counts", "m1", `{"invited":4,"came":2}`), 200)
	w.want("an old receipt", said(first, ""), 200)
	w.want("the change waits", w.do("GET", at, "", keyed(zedKey)), 200, `"invited":4`)
}
