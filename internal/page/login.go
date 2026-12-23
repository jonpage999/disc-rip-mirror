package page

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The page's login: a form, then a session cookie - never HTTP basic auth
// (operator, 2026-12-23 (Wed)). The cookie is its expiry and an HMAC of it,
// keyed by a key derived from the password: it outlives the page's idle
// stop, and a new password ends every session.

const (
	sessionCookie = "disc-rip-session"
	sessionLength = 30 * 24 * time.Hour
	// loginDelay slows a wrong password, and logins are taken one at a
	// time, so guessing runs at about one try a second.
	loginDelay = time.Second
)

func (s *Server) sessionKey() []byte {
	m := hmac.New(sha256.New, []byte(s.Password))
	m.Write([]byte("disc-rip page session key"))
	return m.Sum(nil)
}

func (s *Server) sign(expires int64) string {
	m := hmac.New(sha256.New, s.sessionKey())
	m.Write([]byte("session " + strconv.FormatInt(expires, 10)))
	return hex.EncodeToString(m.Sum(nil))
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// newSession is a cookie for a session from now.
func (s *Server) newSession() *http.Cookie {
	exp := s.now().Add(sessionLength).Unix()
	return &http.Cookie{
		Name: sessionCookie, Value: strconv.FormatInt(exp, 10) + "." + s.sign(exp),
		Path: "/", MaxAge: int(sessionLength / time.Second),
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode,
	}
}

// loggedIn says whether the request carries a session this password signed
// that hasn't expired.
func (s *Server) loggedIn(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return false
	}
	exp, mac, ok := strings.Cut(c.Value, ".")
	if !ok {
		return false
	}
	n, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || s.now().Unix() >= n {
		return false
	}
	return hmac.Equal([]byte(mac), []byte(s.sign(n)))
}

// back is where a login returns to: a path on this page, else the discs.
func back(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, "/\\") || strings.HasPrefix(next, "/login") {
		return "/"
	}
	return next
}

type loginData struct {
	Next  string
	Wrong bool
	Out   bool
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if s.loggedIn(r) {
		http.Redirect(w, r, back(r.URL.Query().Get("next")), http.StatusSeeOther)
		return
	}
	s.render(w, "login.html", loginData{Next: back(r.URL.Query().Get("next")), Out: r.URL.Query().Has("out")})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	next := back(r.FormValue("next"))
	s.loginMu.Lock()
	ok := subtle.ConstantTimeCompare([]byte(r.FormValue("password")), []byte(s.Password)) == 1
	if !ok {
		time.Sleep(s.loginDelay())
	}
	s.loginMu.Unlock()
	if !ok {
		s.logf("WARNING: a wrong password on the login form")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		s.render(w, "login.html", loginData{Next: next, Wrong: true})
		return
	}
	http.SetCookie(w, s.newSession())
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	http.Redirect(w, r, "/login?out", http.StatusSeeOther)
}

func (s *Server) loginDelay() time.Duration {
	if s.LoginDelay > 0 {
		return s.LoginDelay
	}
	return loginDelay
}
