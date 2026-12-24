package main

import (
	"crypto/hmac"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	uiCookie    = "fs_relay_ui"
	uiSession   = 12 * time.Hour
	uiLoginBody = 8 << 10
)

// uiAuth signs a browser in with the admin token. The cookie is
// "<expiry>.<signature>", so the server keeps no session, and a new admin
// token ends every session.
type uiAuth struct {
	token string
	now   func() time.Time
}

// value signs an expiry. The prefix keeps it apart from a client signature.
func (a uiAuth) value(expiry int64) string {
	exp := strconv.FormatInt(expiry, 10)
	return exp + "." + clientSig(a.token, "ui-session:"+exp)
}

func (a uiAuth) signedIn(r *http.Request) bool {
	c, err := r.Cookie(uiCookie)
	if err != nil {
		return false
	}
	exp, _, _ := strings.Cut(c.Value, ".")
	expiry, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || !hmac.Equal([]byte(c.Value), []byte(a.value(expiry))) {
		return false
	}
	return a.now().Unix() < expiry
}

// protect lets a signed-in browser in. Any other request needs the admin
// token as a bearer token.
func (a uiAuth) protect(next http.Handler) http.Handler {
	withHeader := withToken(a.token, next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.signedIn(r) {
			next.ServeHTTP(w, r)
			return
		}
		withHeader.ServeHTTP(w, r)
	})
}

func (a uiAuth) login(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, uiLoginBody)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	if !hmac.Equal([]byte(body.Token), []byte(a.token)) {
		rejectToken(w, r, "wrong token")
		return
	}
	setUICookie(w, r, a.value(a.now().Add(uiSession).Unix()), int(uiSession/time.Second))
}

func (a uiAuth) logout(w http.ResponseWriter, r *http.Request) {
	setUICookie(w, r, "", -1)
}

func setUICookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     uiCookie,
		Value:    value,
		Path:     "/ui",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
		SameSite: http.SameSiteStrictMode,
	})
	w.WriteHeader(http.StatusNoContent)
}
