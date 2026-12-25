package orgstructure

import (
	"encoding/base32"
	"encoding/hex"
	"strings"
)

var short = base32.HexEncoding.WithPadding(base32.NoPadding)

// ShortID writes one of this schema's uuids in 26 characters: a notification
// keeps the record it is about in 30.
func ShortID(uuid string) string {
	raw, err := hex.DecodeString(strings.ReplaceAll(uuid, "-", ""))
	if err != nil || len(raw) != 16 {
		return uuid
	}
	return strings.ToLower(short.EncodeToString(raw))
}

// LongID is the uuid a ShortID stands for, or the text itself when it is not
// one.
func LongID(id string) string {
	raw, err := short.DecodeString(strings.ToUpper(id))
	if err != nil || len(raw) != 16 {
		return id
	}
	h := hex.EncodeToString(raw)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}
