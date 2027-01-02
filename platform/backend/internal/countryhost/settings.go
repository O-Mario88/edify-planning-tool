// Package countryhost is a place countries' copies of Edify run. An engineer
// sets a place up once, on a server with a database server near it. From
// then on it does what the front door's list says: it makes the database of
// each country a platform administrator adds, starts that country's own
// gateway, background jobs and web from the one installed build, keeps them
// running, and tells the front door where they answer.
//
// Adding a country changes no code and installs nothing.
package countryhost

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

// Settings are the place's own.
type Settings struct {
	Env string
	// DoorURL is where the place asks the front door for its work, with Key.
	DoorURL, Key string
	// PublicURL is the one address people open: the front door's.
	PublicURL string
	// Master is what every country's own secrets are made from. It stays in
	// this place, and losing it signs everybody here out.
	Master string
	// AdminURL opens the database server to make databases; Blank names the
	// blank one that is copied.
	AdminURL, Blank string
	// Listen is the address the copies answer on, and Advertise how the
	// front door reaches that address.
	Listen, Advertise string
	FirstPort         int
	// Gateway, Scheduler and Web are the installed build: two programs and
	// the built web's folder. Web may be empty where the phone app only is
	// used.
	Gateway, Scheduler, Web string
	// Shared are the settings every copy here is given (EDIFY_COPY_X is
	// passed on as X), such as the mail server's. {country} in a value is
	// the country's code in small letters.
	Shared map[string]string
	// Guards are the production guard's settings, passed on unchanged.
	Guards map[string]string
}

const sharedPrefix = "EDIFY_COPY_"

// Kept are what the place decides for each copy itself.
var kept = []string{"EDIFY_COUNTRY", "EDIFY_COUNTRIES", "EDIFY_ENV", "EDIFY_DATABASE_URL", "EDIFY_HTTP_ADDR", "EDIFY_JWT_SECRET", "EDIFY_FIELD_ENCRYPTION_KEY", "EDIFY_DOOR_URL",
	"EDIFY_DOOR_KEY", "EDIFY_DOOR_MANAGER_KEY", "EDIFY_APP_BASE_URL", "EDIFY_PUBLIC_BASE_URL", "EDIFY_GATEWAY_URL", "EDIFY_EXISTING_APP_URL",
	"EDIFY_EXISTING_WEB_URL", "EDIFY_DB_ALLOWED_HOSTS", "EDIFY_DB_PRODUCTION_MARKERS", "EDIFY_TRUST_PROXY_HEADERS", "EDIFY_REDIS_URL"}

// Apart must name the country in their value: a shared one would mix two
// countries' files.
var apart = []string{"EDIFY_EVIDENCE_STORAGE_DIR", "EDIFY_OBJECT_STORAGE_BUCKET", "EDIFY_DEV_MAILBOX_DIR", "EDIFY_SMS_DEV_DIR"}

// Load reads the place's settings from the environment.
func Load(environ []string) (Settings, error) {
	env := map[string]string{}
	for _, line := range environ {
		if k, v, ok := strings.Cut(line, "="); ok {
			env[k] = v
		}
	}
	s := Settings{
		Env: env["EDIFY_ENV"], DoorURL: strings.TrimRight(env["EDIFY_DOOR_URL"], "/"), Key: env["EDIFY_DOOR_PLACE_KEY"],
		PublicURL: strings.TrimRight(env["EDIFY_PUBLIC_URL"], "/"), Master: env["EDIFY_HOST_KEY"], AdminURL: env["EDIFY_HOST_DATABASE_URL"],
		Blank: env["EDIFY_HOST_BLANK_DATABASE"], Listen: env["EDIFY_HOST_LISTEN"], Advertise: strings.TrimRight(env["EDIFY_HOST_ADVERTISE"], "/"),
		Gateway: env["EDIFY_HOST_GATEWAY"], Scheduler: env["EDIFY_HOST_SCHEDULER"], Web: env["EDIFY_HOST_WEB"],
		Shared: map[string]string{}, Guards: map[string]string{}, FirstPort: 21000,
	}
	for name, v := range map[string]string{"EDIFY_DOOR_URL": s.DoorURL, "EDIFY_PUBLIC_URL": s.PublicURL, "EDIFY_HOST_DATABASE_URL": s.AdminURL,
		"EDIFY_HOST_BLANK_DATABASE": s.Blank, "EDIFY_HOST_GATEWAY": s.Gateway, "EDIFY_HOST_SCHEDULER": s.Scheduler} {
		if v == "" {
			return s, fmt.Errorf("countryhost: %s is required", name)
		}
	}
	if len(s.Key) < 32 || len(s.Master) < 32 {
		return s, errors.New("countryhost: EDIFY_DOOR_PLACE_KEY and EDIFY_HOST_KEY must be at least 32 characters")
	}
	if s.Listen == "" {
		s.Listen = "127.0.0.1"
	}
	if s.Advertise == "" {
		s.Advertise = "http://" + s.Listen
	}
	for _, raw := range []string{s.DoorURL, s.PublicURL, s.Advertise} {
		if u, err := url.Parse(raw); err != nil || u.Host == "" || u.Path != "" || (u.Scheme != "http" && u.Scheme != "https") {
			return s, fmt.Errorf("countryhost: %q must be a base address such as https://host", raw)
		}
	}
	if raw := env["EDIFY_HOST_FIRST_PORT"]; raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1024 || n > 65535-portsEach*26*26 {
			return s, errors.New("countryhost: EDIFY_HOST_FIRST_PORT must leave room for 1,352 ports after it")
		}
		s.FirstPort = n
	}
	for _, name := range []string{"EDIFY_DB_ALLOWED_HOSTS", "EDIFY_DB_PRODUCTION_MARKERS"} {
		if v := env[name]; v != "" {
			s.Guards[name] = v
		}
	}
	for k, v := range env {
		name, ok := strings.CutPrefix(k, sharedPrefix)
		if !ok || v == "" {
			continue
		}
		if slices.Contains(kept, name) {
			return s, fmt.Errorf("countryhost: %s cannot be shared by the copies", name)
		}
		if slices.Contains(apart, name) && !strings.Contains(v, "{country}") {
			return s, fmt.Errorf("countryhost: %s%s must have {country} in it, so no two countries share files", sharedPrefix, name)
		}
		s.Shared[name] = v
	}
	return s, nil
}

const portsEach = 2

// ports are a country's own, the same after every restart.
func (s Settings) ports(code string) (gateway, web int) {
	at := s.FirstPort + portsEach*(26*int(code[0]-'A')+int(code[1]-'A'))
	return at, at + 1
}

// secret is one of a country's own secrets. No country's can be worked out
// from another's.
func (s Settings) secret(code, use string) []byte {
	mac := hmac.New(sha256.New, []byte(s.Master))
	mac.Write([]byte("edify/" + use + "/" + code))
	return mac.Sum(nil)
}

func text(secret []byte) string { return base64.RawURLEncoding.EncodeToString(secret) }

// CopyKey is what the country's copy speaks to the front door with.
func (s Settings) CopyKey(code string) string { return text(s.secret(code, "door")) }

// DatabasePassword is the copy's to its own database.
func (s Settings) DatabasePassword(code string) string { return text(s.secret(code, "database")) }

// Link is an address that opens the country's copy at path.
func (s Settings) Link(code, path string) string { return s.PublicURL + "/c/" + code + path }

// environment is everything a country's programs are told. The place's own
// keys and its database administrator's address are not among it.
func (s Settings) environment(c homecountry.Settings, databaseURL string) ([]string, error) {
	country, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	gateway, _ := s.ports(c.Code)
	env := map[string]string{
		"PATH": os.Getenv("PATH"), "HOME": os.Getenv("HOME"), "NODE_ENV": "production", "NEXT_TELEMETRY_DISABLED": "1",
		"EDIFY_COUNTRY": string(country), "EDIFY_COUNTRIES": "totals", "EDIFY_ENV": s.Env, "EDIFY_DATABASE_URL": databaseURL,
		"EDIFY_HTTP_ADDR":            fmt.Sprintf("%s:%d", s.Listen, gateway),
		"EDIFY_JWT_SECRET":           text(s.secret(c.Code, "sessions")),
		"EDIFY_FIELD_ENCRYPTION_KEY": hex.EncodeToString(s.secret(c.Code, "fields")),
		"EDIFY_DOOR_URL":             s.DoorURL,
		"EDIFY_DOOR_KEY":             s.CopyKey(c.Code),
		"EDIFY_APP_BASE_URL":         s.Link(c.Code, ""),
		"EDIFY_PUBLIC_BASE_URL":      s.Link(c.Code, ""),
		"EDIFY_TRUST_PROXY_HEADERS":  "true",
		"EDIFY_GATEWAY_URL":          fmt.Sprintf("http://%s:%d", s.Listen, gateway),
		"EDIFY_DB_MAX_CONNS":         "12",
	}
	for k, v := range s.Guards {
		env[k] = v
	}
	for k, v := range s.Shared {
		env[k] = strings.ReplaceAll(v, "{country}", strings.ToLower(c.Code))
	}
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	slices.Sort(out)
	return out, nil
}
