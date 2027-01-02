package config

import (
	"fmt"
	"net/url"
	"strings"
)

const (
	envDoorURL        = "EDIFY_DOOR_URL"
	envDoorKey        = "EDIFY_DOOR_KEY"
	envDoorManagerKey = "EDIFY_DOOR_MANAGER_KEY"
)

// Door is where this copy tells the front door (cmd/frontdoor) whom it can
// sign in and its totals. Empty: the copy stands alone.
type Door struct {
	URL string
	// Key is this copy's own.
	Key string
	// ManagerKey is held only by the copy whose administrators may add
	// countries. Empty: this copy's Countries page cannot add one.
	ManagerKey string
}

func loadDoor(getenv func(string) string) (Door, error) {
	d := Door{URL: strings.TrimRight(strings.TrimSpace(getenv(envDoorURL)), "/"), Key: getenv(envDoorKey), ManagerKey: getenv(envDoorManagerKey)}
	if d.URL == "" {
		if d.Key != "" || d.ManagerKey != "" {
			return Door{}, fmt.Errorf("config: %s is required with the front door's keys", envDoorURL)
		}
		return d, nil
	}
	parsed, err := url.Parse(d.URL)
	if err != nil || parsed.Host == "" || parsed.Path != "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return Door{}, fmt.Errorf("config: %s must be a base URL such as https://host", envDoorURL)
	}
	if host := strings.ToLower(parsed.Hostname()); host == productionSite || strings.HasSuffix(host, "."+productionSite) {
		return Door{}, fmt.Errorf("config: %s points at the production site; this build may not use it", envDoorURL)
	}
	if len(d.Key) < minSecretLength || (d.ManagerKey != "" && len(d.ManagerKey) < minSecretLength) {
		return Door{}, fmt.Errorf("config: the front door's keys must be at least %d characters", minSecretLength)
	}
	return d, nil
}
