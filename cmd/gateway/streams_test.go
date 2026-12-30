package main

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestLinksExpire(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLinks("")
		token := strings.Split(l.start("one"), "/")[3]
		time.Sleep(startLinkLife - time.Second)
		if !l.checkStart("one", token) {
			t.Error("a start link expired early")
		}
		time.Sleep(time.Second)
		if l.checkStart("one", token) {
			t.Error("a start link never expires")
		}
		if newLinks("").checkStart("one", strings.Split(l.start("one"), "/")[3]) {
			t.Error("two gateways without a key made the same one")
		}
	})
}

func TestStreamsLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newStreams(2)
		use := func(p pass, address string, want error) {
			t.Helper()
			if err := s.use(p, address); err != want {
				t.Errorf("got %v, want %v", err, want)
			}
		}
		a, b, c := newPass(), newPass(), newPass()
		use(a, "home", nil)
		use(b, "home", nil)
		use(c, "home", errTooMany)
		use(c, "work", nil)
		// Taking a stream along to another address counts there.
		use(c, "home", errTooMany)
		use(a, "work", nil)
		use(c, "work", nil)
		use(b, "work", errTooMany)

		// Only b goes silent, which makes room for one more.
		time.Sleep(openFor / 2)
		use(a, "home", nil)
		time.Sleep(openFor / 2)
		use(a, "home", nil)
		use(newPass(), "home", nil)
		if !s.full("home") || s.full("work") {
			t.Error("wrong addresses are full")
		}
		use(b, "home", errTooMany)
		time.Sleep(openFor)
		use(b, "home", nil) // after a dropped connection
	})
}

func TestLinksStopWorkingAfterUse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newStreams(10)
		playing, unused := newPass(), newPass()
		for range 100 {
			time.Sleep(6 * time.Second)
			if err := s.use(playing, "home"); err != nil {
				t.Fatalf("a player that never stopped: %v", err)
			}
		}
		if err := s.use(unused, "home"); err != errExpired {
			t.Errorf("a link first used after 10 minutes: %v", err)
		}

		// A restarted gateway lets players carry on, but not for long.
		s = newStreams(10)
		time.Sleep(6 * time.Second)
		if err := s.use(playing, "home"); err != nil {
			t.Errorf("after a restart: %v", err)
		}
		time.Sleep(linkIdle)
		if err := s.use(playing, "home"); err != errExpired {
			t.Errorf("a player that left: %v", err)
		}
		s.count("", "", time.Now())
		if err := s.use(playing, "home"); err != errExpired || len(s.byID) != 0 {
			t.Errorf("once forgotten: %v, %d left", err, len(s.byID))
		}
	})
}

func TestNetwork(t *testing.T) {
	for in, want := range map[string]string{
		"192.168.1.5":          "192.168.1.5",
		"::ffff:192.168.1.5":   "192.168.1.5",
		"2001:db8:1:2:3:4:5:6": "2001:db8:1:2::/64",
		"2001:db8:1:2::9":      "2001:db8:1:2::/64",
		"fe80::1%eth0":         "fe80::/64",
		"something else":       "something else",
	} {
		if got := network(in); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}
