package server

import (
	"net/netip"
	"sync"
	"time"
)

// allowance is how many attempts may come at once, and how long it takes until one more is allowed.
type allowance struct {
	atOnce int
	every  time.Duration
}

// attempts slows down guessing, for each address and for all together. It never blocks for good. An address from which the
// owner has logged in before is not held up by the attempts of others, so guessing from many addresses does not lock the
// owner out there. Nothing of it is stored.
type attempts struct {
	mutex      sync.Mutex
	perAddress allowance
	inTotal    allowance
	// Each value is when all attempts will be allowed again. A past one means now.
	addresses map[netip.Prefix]time.Time
	total     time.Time
	trusted   map[netip.Prefix]bool
	now       func() time.Time
}

func newAttempts(perAddress, inTotal allowance) *attempts {
	return &attempts{perAddress: perAddress, inTotal: inTotal, addresses: map[netip.Prefix]time.Time{}, trusted: map[netip.Prefix]bool{}, now: time.Now}
}

// mostAddresses limits the memory. Further addresses share one entry.
const mostAddresses = 10_000

// use takes one attempt, or returns how long to wait for it.
func (a *attempts) use(address netip.Prefix) (wait time.Duration) {
	a.mutex.Lock()
	defer a.mutex.Unlock()
	now := a.now()
	address = a.entry(address, now)
	ofAddress, wait := a.perAddress.take(a.addresses[address], now)
	if wait > 0 {
		return wait
	}
	if !a.trusted[address] {
		ofTotal, wait := a.inTotal.take(a.total, now)
		if wait > 0 {
			return wait
		}
		a.total = ofTotal
	}
	a.addresses[address] = ofAddress
	return 0
}

func (l allowance) take(free, now time.Time) (freeAfter time.Time, wait time.Duration) {
	if free.Before(now) {
		free = now
	}
	free = free.Add(l.every)
	return free, max(free.Sub(now)-time.Duration(l.atOnce)*l.every, 0)
}

func (a *attempts) entry(address netip.Prefix, now time.Time) netip.Prefix {
	if _, isKnown := a.addresses[address]; isKnown || len(a.addresses) < mostAddresses {
		return address
	}
	for old, free := range a.addresses {
		if !free.After(now) {
			delete(a.addresses, old)
		}
	}
	if len(a.addresses) < mostAddresses {
		return address
	}
	return netip.Prefix{}
}

// succeeded gives back every attempt of this address, and trusts it from now on.
func (a *attempts) succeeded(address netip.Prefix) {
	a.mutex.Lock()
	defer a.mutex.Unlock()
	delete(a.addresses, address)
	a.trusted[address] = true
}
