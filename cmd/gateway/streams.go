package main

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"
)

const (
	// Players ask for something about once per segment. One that has been silent
	// for this long doesn't count towards the limit any more. Someone who tries
	// several stations quickly has a few open for this long.
	openFor = 20 * time.Second
	// A player's links stop working after this long without use. Until then it
	// can pick up again after losing its connection.
	linkIdle = 5 * time.Minute
)

var (
	errTooMany = errors.New("too many streams are open from this address")
	errExpired = errors.New("this link has expired")
)

// streams keeps track of which players are streaming, and limits how many can at
// once from one address. It is only in memory: addresses are never written
// anywhere or passed on.
type streams struct {
	limit   int
	started time.Time

	mu   sync.Mutex
	byID map[string]*openStream
}

type openStream struct {
	address string
	last    time.Time
}

func newStreams(limit int) *streams {
	return &streams{limit: limit, started: time.Now(), byID: make(map[string]*openStream)}
}

// use records that a player used one of its links, unless it may not.
func (s *streams) use(p pass, address string) error {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.byID[p.listener]
	switch {
	case o != nil && now.Sub(o.last) >= linkIdle:
		return errExpired
	case o == nil:
		// Either the player just got it, or it was playing when the gateway
		// restarted.
		restarted := p.issued.Before(s.started) && now.Sub(s.started) < linkIdle
		if now.Sub(p.issued) >= linkIdle && !restarted {
			return errExpired
		}
	case o.address == address && now.Sub(o.last) < openFor:
		o.last = now
		return nil
	}
	if s.count(address, p.listener, now) >= s.limit {
		return errTooMany
	}
	s.byID[p.listener] = &openStream{address: address, last: now}
	return nil
}

// full reports whether an address can't open another stream now.
func (s *streams) full(address string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.count(address, "", time.Now()) >= s.limit
}

// count returns how many streams other than except an address has open. It also
// forgets the ones whose links have expired.
func (s *streams) count(address, except string, now time.Time) int {
	n := 0
	for id, o := range s.byID {
		idle := now.Sub(o.last)
		if idle >= linkIdle {
			delete(s.byID, id)
		} else if idle < openFor && o.address == address && id != except {
			n++
		}
	}
	return n
}

// directAddress is where a request came from.
func directAddress(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return network(host)
}

// proxiedAddress is where listener-web says a request came from. Only use it for
// requests that can't have come from anyone else.
func proxiedAddress(r *http.Request) string {
	if address := r.Header.Get("X-Listener-Address"); address != "" {
		return network(address)
	}
	return directAddress(r)
}

// network returns what counts as one address. With IPv6 a home has a whole /64
// to choose from.
func network(address string) string {
	ip, err := netip.ParseAddr(address)
	if err != nil {
		return address
	}
	ip = ip.Unmap().WithZone("")
	if ip.Is4() {
		return ip.String()
	}
	prefix, _ := ip.Prefix(64)
	return prefix.String()
}
