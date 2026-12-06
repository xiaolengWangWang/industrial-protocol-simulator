package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSecurityLogoutRevokesSession(t *testing.T) {
	api := &webAPI{}
	token := api.newSessionToken(time.Now().Add(time.Hour))
	req := httptest.NewRequest(http.MethodPost, "/logout", nil)
	req.AddCookie(&http.Cookie{Name: webSessionCookieName, Value: token})
	if !api.hasValidSession(req) { t.Fatal("session not valid") }
	api.handleLogout(httptest.NewRecorder(), req)
	if api.hasValidSession(req) { t.Fatal("session still valid after logout") }
}
