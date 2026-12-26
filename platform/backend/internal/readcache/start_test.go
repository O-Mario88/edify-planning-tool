package readcache

import (
	"testing"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/config"
)

// A process that keeps nothing tells nobody what it changes, so the database
// must do it: it may not go by the name the database keeps quiet about.
func TestAProcessThatTellsNobodyGoesByAnotherName(t *testing.T) {
	redis := config.Config{RedisURL: "redis://cache:6379/0"}
	for _, c := range []struct {
		cfg     config.Config
		setting string
		want    string
	}{
		{redis, "", "edify-gateway"},
		{redis, " Memory,Exact ", "edify-gateway"},
		{config.Config{}, "memory", "edify-gateway"},
		{redis, "off", "edify-gateway-direct"},
		{config.Config{}, "", "edify-gateway-direct"},
		{config.Config{RedisURL: redis.RedisURL, ExistingAppURL: "http://django"}, "", "edify-gateway-direct"},
	} {
		if got := SessionName("edify-gateway", c.cfg, c.setting); got != c.want {
			t.Errorf("SessionName(%+v, %q) = %s, want %s", c.cfg, c.setting, got, c.want)
		}
	}
}
