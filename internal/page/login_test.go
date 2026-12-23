package page

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"disc-rip/internal/job"
)

// anon sends a request with the cookies given and nothing else.
func (s *scene) anon(method, path string, form url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	s.t.Helper()
	body := strings.NewReader("")
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	w := httptest.NewRecorder()
	s.h.ServeHTTP(w, req)
	return w
}

func sessionFrom(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == sessionCookie {
			return c
		}
	}
	t.Fatalf("no session cookie set: %d %s", w.Code, w.Body)
	return nil
}

// The page is a login form until the password is given - never HTTP basic
// auth - then a session cookie, HttpOnly, Secure and SameSite=Strict, that
// lasts 30 days, back to the page first asked for; log out ends it.
func TestLogin(t *testing.T) {
	s := newScene(t, func(d string) *job.Result { return aFilm(t, d) })
	page := "/job/" + jobName + "?find=x"

	w := s.anon("GET", page, nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login?next="+url.QueryEscape(page) {
		t.Fatalf("not logged in: %d %q", w.Code, w.Header().Get("Location"))
	}
	if w.Header().Get("WWW-Authenticate") != "" {
		t.Error("asked for basic auth")
	}
	w = s.anon("GET", "/login?next="+url.QueryEscape(page), nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `type="password"`) || !strings.Contains(w.Body.String(), `name="next" value="`+page+`"`) {
		t.Fatalf("the login form: %d %s", w.Code, w.Body)
	}
	if w := s.anon("GET", "/static/style.css", nil); w.Code != http.StatusOK {
		t.Errorf("the stylesheet before login: %d", w.Code)
	}

	for _, pw := range []string{"", "wrong", "pw "} {
		w := s.anon("POST", "/login", url.Values{"password": {pw}, "next": {page}})
		if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "FAIL:</b> wrong password") {
			t.Errorf("password %q: %d %s", pw, w.Code, w.Body)
		}
		for _, c := range w.Result().Cookies() {
			if c.Name == sessionCookie {
				t.Errorf("password %q set a session", pw)
			}
		}
	}

	w = s.anon("POST", "/login", url.Values{"password": {"pw"}, "next": {page}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != page {
		t.Fatalf("logging in: %d %q", w.Code, w.Header().Get("Location"))
	}
	c := sessionFrom(t, w)
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.MaxAge != 30*24*3600 {
		t.Errorf("the cookie: %+v", c)
	}
	if w := s.anon("GET", page, nil, c); w.Code != http.StatusOK {
		t.Errorf("logged in: %d", w.Code)
	}
	if w := s.anon("GET", "/login", nil, c); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Errorf("the login form when logged in: %d %q", w.Code, w.Header().Get("Location"))
	}
	if w := s.anon("GET", "/", nil, c); !strings.Contains(w.Body.String(), `action="/logout"`) {
		t.Error("no log out button")
	}

	w = s.anon("POST", "/logout", nil, c)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login?out" {
		t.Fatalf("logging out: %d %q", w.Code, w.Header().Get("Location"))
	}
	if gone := sessionFrom(t, w); gone.MaxAge >= 0 || gone.Value != "" {
		t.Errorf("log out left the cookie: %+v", gone)
	}
	if w := s.anon("GET", "/login?out", nil); !strings.Contains(w.Body.String(), "ok:</b> logged out") {
		t.Error("no logged out message")
	}
}

// A session ends at 30 days, with a new password, or when its value is
// anything this password didn't sign; a form needs one as a page does.
func TestSessionsRefused(t *testing.T) {
	s := newScene(t, func(d string) *job.Result { return aFilm(t, d) })
	good := s.srv.newSession()
	exp, _, _ := strings.Cut(good.Value, ".")
	for name, v := range map[string]string{
		"empty":      "",
		"no mac":     exp,
		"wrong mac":  exp + "." + strings.Repeat("0", 64),
		"later":      "99999999999." + s.srv.sign(99999999999)[:63] + "0",
		"not a time": "x." + s.srv.sign(0),
	} {
		if w := s.anon("GET", "/", nil, &http.Cookie{Name: sessionCookie, Value: v}); w.Code != http.StatusSeeOther {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if w := s.anon("POST", "/job/"+jobName+"/identify", url.Values{"kind": {"movie"}, "title": {"X"}, "year": {"2001"}}); w.Code != http.StatusUnauthorized {
		t.Errorf("a form without a session: %d", w.Code)
	}

	// 30 days on.
	start := s.srv.Now
	s.srv.Now = func() time.Time { return start().Add(30*24*time.Hour + time.Second) }
	if w := s.anon("GET", "/", nil, good); w.Code != http.StatusSeeOther {
		t.Errorf("a session 30 days old: %d", w.Code)
	}
	s.srv.Now = start

	// A new password.
	s.srv.Password = "new"
	if w := s.anon("GET", "/", nil, good); w.Code != http.StatusSeeOther {
		t.Errorf("a session from the old password: %d", w.Code)
	}
}

// A login returns only to a path on this page.
func TestLoginGoesBackOnlyHere(t *testing.T) {
	for next, want := range map[string]string{
		"":                      "/",
		"/job/x":                "/job/x",
		"//evil.example/":       "/",
		"/\\evil.example":       "/",
		"https://evil.example/": "/",
		"/login?next=/login":    "/",
	} {
		if got := back(next); got != want {
			t.Errorf("back(%q) = %q, want %q", next, got, want)
		}
	}
}

// A login form from another site is refused before the password is looked at.
func TestLoginFromAnotherSite(t *testing.T) {
	s := newScene(t, func(d string) *job.Result { return aFilm(t, d) })
	req := httptest.NewRequest("POST", "/login", strings.NewReader(url.Values{"password": {"pw"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	s.h.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden || len(w.Result().Cookies()) != 0 {
		t.Errorf("a cross-site login: %d %v", w.Code, w.Result().Cookies())
	}
}
