package yandex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

var (
	// ErrPending is the user not having entered the code yet: poll again after the interval.
	ErrPending = errors.New("yandex: waiting for the code to be entered")
	// ErrCodeExpired is the code running out before it was entered: ask for a new one.
	ErrCodeExpired = errors.New("yandex: the code has expired")
)

// DeviceCode is a sign-in in progress: the user opens VerificationURL on another device and types
// UserCode; the app polls with DeviceCode every Interval until ExpiresIn has passed.
type DeviceCode struct {
	DeviceCode, UserCode, VerificationURL string
	ExpiresIn, Interval                   time.Duration
}

// RequestCode starts signing in on another device. deviceID identifies this device to Yandex for
// the life of the sign-in; deviceName is what the user's Yandex ID lists it as.
func (c *Client) RequestCode(ctx context.Context, deviceID, deviceName string) (DeviceCode, error) {
	body, err := c.postForm(ctx, OAuthBase+"/device/code", url.Values{
		"client_id": {ClientID}, "device_id": {deviceID}, "device_name": {deviceName}})
	if err != nil {
		return DeviceCode{}, err
	}
	var r struct {
		DeviceCode      string `json:"device_code"`
		UserCode        string `json:"user_code"`
		VerificationURL string `json:"verification_url"`
		ExpiresIn       int    `json:"expires_in"`
		Interval        int    `json:"interval"`
	}
	if json.Unmarshal(body, &r) != nil || r.DeviceCode == "" || r.UserCode == "" {
		return DeviceCode{}, fmt.Errorf("yandex: device/code: unreadable reply")
	}
	// Without these, a sign-in loop would ask for codes back to back: use Yandex's usual values.
	if r.Interval < 1 {
		r.Interval = 5
	}
	if r.ExpiresIn < 1 {
		r.ExpiresIn = 300
	}
	return DeviceCode{DeviceCode: r.DeviceCode, UserCode: r.UserCode, VerificationURL: r.VerificationURL,
		ExpiresIn: time.Duration(r.ExpiresIn) * time.Second, Interval: time.Duration(r.Interval) * time.Second}, nil
}

// PollToken asks once whether the code was entered: the token when it was, ErrPending while it
// wasn't, ErrCodeExpired once it ran out.
func (c *Client) PollToken(ctx context.Context, code DeviceCode) (string, error) {
	body, err := c.postForm(ctx, OAuthBase+"/token", url.Values{
		"grant_type": {"device_code"}, "code": {code.DeviceCode},
		"client_id": {ClientID}, "client_secret": {ClientSecret}})
	var se *StatusError
	if errors.As(err, &se) && se.Status == 400 {
		switch {
		case strings.HasPrefix(se.Reason, "authorization_pending"):
			return "", ErrPending
		// Yandex says invalid_grant "Code has expired"; OAuth's standard name is expired_token.
		case strings.HasPrefix(se.Reason, "invalid_grant"), strings.HasPrefix(se.Reason, "expired_token"):
			return "", ErrCodeExpired
		}
	}
	if err != nil {
		return "", err
	}
	var r struct {
		AccessToken string `json:"access_token"`
	}
	if json.Unmarshal(body, &r) != nil || r.AccessToken == "" {
		return "", fmt.Errorf("yandex: token: unreadable reply")
	}
	return r.AccessToken, nil
}
