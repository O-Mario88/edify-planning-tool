package pushdelivery

import (
	"errors"
	"strings"
)

// ErrNotADevice is an address or keys no push service gives out.
var ErrNotADevice = errors.New("push: that is not a device")

// PublicKey is the key a browser signs up with, or "" where Web Push is not
// set up here.
func (s Senders) PublicKey() string {
	if s.Web == nil {
		return ""
	}
	return strings.TrimSpace(s.Web.Config.PublicKey)
}

// Ready is whether a device of this kind, with this address, can be sent to.
func (s Senders) Ready(kind, endpoint string) bool { return s.ready(kind, endpoint) }

// AppReady is whether the Edify app can be told on that phone system
// ("android" or "ios").
func (s Senders) AppReady(platform string) bool {
	switch platform {
	case "android":
		return s.FCM != nil
	case "ios":
		return s.FCM != nil || s.APNs != nil
	}
	return false
}

// CheckBrowser refuses a subscription no browser gives: an address that is
// not a push service's, or keys of the wrong shape (push.subscribe).
func CheckBrowser(endpoint, p256dh, auth string, extraHosts []string) error {
	if len(endpoint) > 2048 || !allowedEndpoint(endpoint, extraHosts) {
		return ErrNotADevice
	}
	public, err := unb64url(p256dh)
	if err != nil || len(public) != 65 || public[0] != 4 {
		return ErrNotADevice
	}
	if secret, err := unb64url(auth); err != nil || len(secret) != 16 {
		return ErrNotADevice
	}
	return nil
}

// CheckApp refuses a token neither Firebase nor Apple gives (push.register_app).
func (s Senders) CheckApp(platform, token string) error {
	if platform == "ios" && validAPNsToken(token) {
		if s.APNs == nil {
			return ErrNotADevice
		}
		return nil
	}
	if (platform != "ios" && platform != "android") || !validFCMToken(token) || s.FCM == nil {
		return ErrNotADevice
	}
	return nil
}
