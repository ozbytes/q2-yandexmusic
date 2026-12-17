package yandex

import "context"

// Account is who the token signs in as. Name is for showing: the full name, else the display name
// (which Yandex often sets to the email login), else the login. ServiceAvailable is false where
// Yandex Music isn't offered, judged by where the request comes from.
type Account struct {
	UID                       int64
	Login, Name               string
	HasPlus, ServiceAvailable bool
}

// Account reads the signed-in account. A token Yandex no longer knows reads as ErrUnauthorized,
// whether Yandex refuses it or answers without a user.
func (c *Client) Account(ctx context.Context) (Account, error) {
	var r struct {
		Account struct {
			UID              int64  `json:"uid"`
			Login            string `json:"login"`
			DisplayName      string `json:"displayName"`
			FullName         string `json:"fullName"`
			ServiceAvailable bool   `json:"serviceAvailable"`
		} `json:"account"`
		Plus struct {
			HasPlus bool `json:"hasPlus"`
		} `json:"plus"`
	}
	if err := c.get(ctx, "/account/status", &r); err != nil {
		return Account{}, err
	}
	a := r.Account
	if a.UID == 0 {
		return Account{}, ErrUnauthorized
	}
	name := a.FullName
	if name == "" {
		name = a.DisplayName
	}
	if name == "" {
		name = a.Login
	}
	return Account{UID: a.UID, Login: a.Login, Name: name, HasPlus: r.Plus.HasPlus,
		ServiceAvailable: a.ServiceAvailable}, nil
}
