package controllers

import (
	"sync"
	"time"
)

// Failed local logins are limited per username: after loginFreeAttempts
// failures, every next attempt has to wait, starting at loginFirstDelay and
// doubling with every further failure up to loginMaxDelay. A successful
// login (or a new password set by an admin) clears the count; so does a day
// without failures. Unknown usernames are treated the same, so the delay
// does not reveal which accounts exist.
//
// The counts are kept in memory: a restart of Locutus clears them.
//
// TODO: also limit failed logins per client IP address. This needs the real
// address of the client behind a reverse proxy (X-Forwarded-For from a
// trusted proxy only); without it every user behind the proxy would share
// one limit.
const (
	loginFreeAttempts = 3
	loginFirstDelay   = time.Minute
	loginMaxDelay     = time.Hour
	loginForget       = 24 * time.Hour
	maxThrottleKey    = 256 // longer usernames are cut off for the count
	throttlePruneSize = 10000
)

type loginAttempts struct {
	failures int
	until    time.Time // no attempt is accepted before this time
	last     time.Time // time of the last failure
}

type loginThrottle struct {
	mu  sync.Mutex
	m   map[string]*loginAttempts
	now func() time.Time
}

func newLoginThrottle() *loginThrottle {
	return &loginThrottle{m: map[string]*loginAttempts{}, now: time.Now}
}

func throttleKey(username string) string {
	if len(username) > maxThrottleKey {
		return username[:maxThrottleKey]
	}
	return username
}

// wait returns how long the user still has to wait before a login attempt
// is accepted; 0 when an attempt is allowed now.
func (t *loginThrottle) wait(username string) time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	a := t.m[throttleKey(username)]
	if a == nil {
		return 0
	}
	if d := a.until.Sub(t.now()); d > 0 {
		return d
	}
	return 0
}

// fail records a failed attempt and returns the delay it causes (0 for the
// first attempts).
func (t *loginThrottle) fail(username string) time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	if len(t.m) >= throttlePruneSize {
		t.prune(now)
	}
	key := throttleKey(username)
	a := t.m[key]
	if a == nil || now.Sub(a.last) > loginForget {
		a = &loginAttempts{}
		t.m[key] = a
	}
	a.failures++
	a.last = now
	if a.failures < loginFreeAttempts {
		return 0
	}
	delay := loginMaxDelay
	if n := a.failures - loginFreeAttempts; n < 7 { // 2^6 minutes is already past the maximum
		delay = min(loginFirstDelay<<n, loginMaxDelay)
	}
	a.until = now.Add(delay)
	return delay
}

// reset clears the failed attempts of a user.
func (t *loginThrottle) reset(username string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.m, throttleKey(username))
}

// prune drops the entries that no longer delay anything.
func (t *loginThrottle) prune(now time.Time) {
	for k, a := range t.m {
		if now.Sub(a.last) > loginForget && !now.Before(a.until) {
			delete(t.m, k)
		}
	}
}
