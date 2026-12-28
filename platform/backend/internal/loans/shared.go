package loans

import (
	"net/http"
)

// What the school loan pages share with Edify's other pages for people
// without an account, so that all of them look and are guarded alike.

// PageHeaders are the public pages' hardening (pageHeaders).
func PageHeaders(writer http.ResponseWriter) { pageHeaders(writer) }

// ClientKey is a keyed hash of a caller's address, for rate limits.
func ClientKey(keys Keys, trustProxy bool, request *http.Request) string {
	return clientKey(keys, trustProxy, request)
}

// AssetVersion changes whenever /apply/static does.
func AssetVersion() string { return assetVersion() }

// QR is a link as a picture a phone's camera opens.
func QR(link string) ([]byte, error) { return qrPNG(link) }

// FormKey is whether a form's own key is one NewIdempotencyKey made.
func FormKey(key string) bool { return idempotencyPattern.MatchString(key) }
