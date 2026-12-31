// Package memdedup is the memory behind the MemoryDeduper of every package
// that receives the bank's requests: a set of the last keys used, and claims
// with tokens.
package memdedup

import (
	"errors"
	"strconv"
	"sync"
	"time"
)

// DefaultCapacity is the capacity of a set made without one.
const DefaultCapacity = 100_000

// ErrClaimLost is returned by [Set.Complete] and [Set.Release] when the key is
// not held with that token.
var ErrClaimLost = errors.New("the key is not held with this claim token")

// State is what [Set.Claim] found, with the values of the ClaimState types.
type State int

const (
	Acquired State = iota + 1
	Done
	Busy
)

// WebhookSet returns the set of a *webhook.MemoryDeduper. Package webhook
// installs it, for package corporate, which shares that type.
var WebhookSet func(d any) *Set

// Set holds the last keys used, up to its capacity, and any number of
// claims. The zero value is ready to use, with [DefaultCapacity]. It is safe
// for concurrent use.
type Set struct {
	now func() time.Time // time.Now when nil; for tests

	mu         sync.Mutex
	capacity   int
	index      map[string]*entry
	head, tail *entry // head is the last used
	claims     map[string]string
	lastToken  uint64

	window time.Duration // 0 until Watch
	said   time.Time
	early  bool
}

type entry struct {
	key        string
	prev, next *entry
	used       int64 // Unix nanoseconds
}

// New returns a set; a capacity ≤ 0 means [DefaultCapacity].
func New(capacity int) *Set {
	s := &Set{}
	s.Init(capacity)

	return s
}

// Init sets the capacity of a set that has none yet.
func (s *Set) Init(capacity int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.init(capacity)
}

func (s *Set) init(capacity int) {
	if s.index != nil {
		return
	}
	if capacity <= 0 {
		capacity = DefaultCapacity
	}
	s.capacity = capacity
	s.index = make(map[string]*entry)
	s.claims = make(map[string]string)
}

func (s *Set) time() time.Time {
	if s.now != nil {
		return s.now()
	}

	return time.Now()
}

// Has reports whether key is in the set. A lookup counts as a use.
func (s *Set) Has(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.use(key)
}

// use moves key to the front and reports whether it was there.
func (s *Set) use(key string) bool {
	e, ok := s.index[key]
	if !ok {
		return false
	}
	s.unlink(e)
	s.pushFront(e)

	return true
}

// Add puts key into the set, in place of the least recently used one when
// the set is full. An empty key is ignored.
func (s *Set) Add(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.add(key)
}

func (s *Set) add(key string) {
	if key == "" || s.use(key) {
		return
	}
	s.init(0)
	if len(s.index) == s.capacity {
		s.forgetLast()
	}
	e := &entry{key: key}
	s.index[key] = e
	s.pushFront(e)
}

// Remove takes key out of the set. Claims stay.
func (s *Set) Remove(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.index[key]; ok {
		s.unlink(e)
		delete(s.index, key)
	}
}

func (s *Set) forgetLast() {
	e := s.tail
	s.unlink(e)
	delete(s.index, e.key)
	now := s.time()
	if now.Sub(time.Unix(0, e.used)) < s.window && (s.said.IsZero() || now.Sub(s.said) >= s.window) {
		s.early = true
		s.said = now
	}
}

func (s *Set) unlink(e *entry) {
	if e.prev != nil {
		e.prev.next = e.next
	} else {
		s.head = e.next
	}
	if e.next != nil {
		e.next.prev = e.prev
	} else {
		s.tail = e.prev
	}
	e.prev, e.next = nil, nil
}

func (s *Set) pushFront(e *entry) {
	e.used = s.time().UnixNano()
	e.next = s.head
	if s.head != nil {
		s.head.prev = e
	} else {
		s.tail = e
	}
	s.head = e
}

// Len returns the number of keys, claims not counted.
func (s *Set) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return len(s.index)
}

// Claim takes key, unless it is in the set or already taken. The token is for
// Complete or Release. A claim stays until one of them, whatever else the set
// forgets.
func (s *Set) Claim(key string) (State, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.init(0)
	if s.use(key) {
		return Done, ""
	}
	if _, held := s.claims[key]; held {
		return Busy, ""
	}
	s.lastToken++
	token := strconv.FormatUint(s.lastToken, 10)
	s.claims[key] = token

	return Acquired, token
}

// Complete puts a claimed key into the set.
func (s *Set) Complete(key, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.drop(key, token); err != nil {
		return err
	}
	s.add(key)

	return nil
}

// Release drops a claim.
func (s *Set) Release(key, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.drop(key, token)
}

func (s *Set) drop(key, token string) error {
	if held, ok := s.claims[key]; !ok || held != token {
		return ErrClaimLost
	}
	delete(s.claims, key)

	return nil
}

// Watch makes the set notice when it forgets a key used less than window
// ago. Of several calls the longest window counts.
func (s *Set) Watch(window time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.window = max(s.window, window)
}

// ForgotTooEarly reports, at most once per window, that the set forgot a key
// used less than the window ago.
func (s *Set) ForgotTooEarly() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	early := s.early
	s.early = false

	return early
}
