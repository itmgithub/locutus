package controllers

import (
	"testing"
	"time"
)

func TestLoginThrottle(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	th := newLoginThrottle()
	th.now = func() time.Time { return now }

	for i := 1; i < loginFreeAttempts; i++ {
		if d := th.fail("admin"); d != 0 {
			t.Fatalf("failure %d: delay %s, want none", i, d)
		}
	}
	want := []time.Duration{1, 2, 4, 8, 16, 32, 60, 60}
	for i, w := range want {
		d := th.fail("admin")
		if d != w*time.Minute {
			t.Errorf("failure %d: delay %s, want %s", loginFreeAttempts+i, d, w*time.Minute)
		}
		if got := th.wait("admin"); got != d {
			t.Errorf("wait %s, want %s", got, d)
		}
		if th.wait("other") != 0 {
			t.Error("another username must not wait")
		}
		now = now.Add(d)
		if th.wait("admin") != 0 {
			t.Error("after the delay an attempt must be allowed")
		}
	}
	th.reset("admin")
	if d := th.fail("admin"); d != 0 {
		t.Errorf("after reset: delay %s, want none", d)
	}
	// A day without failures starts the count again.
	th.fail("admin")
	th.fail("admin")
	now = now.Add(loginForget + time.Hour)
	if d := th.fail("admin"); d != 0 {
		t.Errorf("after a day: delay %s, want none", d)
	}
	if waitMinutes(61*time.Second) != 2 || waitMinutes(time.Minute) != 1 {
		t.Error("waitMinutes rounds up")
	}
}
