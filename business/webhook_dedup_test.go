package business

import (
	"strconv"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMemoryDeduper_Capacity(t *testing.T) {
	var zero MemoryDeduper
	for name, d := range map[string]*MemoryDeduper{
		"capacity 0": NewMemoryDeduper(0), "negative": NewMemoryDeduper(-1), "zero value": &zero,
	} {
		t.Run(name, func(t *testing.T) {
			assert.Zero(t, d.Len())
			assert.False(t, d.Has("0"))
			for i := range 100_000 {
				d.Add(strconv.Itoa(i))
			}
			assert.Equal(t, 100_000, d.Len())
			assert.True(t, d.Has("0"), "the lookup makes 0 the most recently used")
			d.Add("one more")
			assert.Equal(t, 100_000, d.Len())
			assert.True(t, d.Has("0"))
			assert.False(t, d.Has("1"), "the least recently used key is forgotten")
			assert.True(t, d.Has("2"))
		})
	}
}

func TestMemoryDeduper_AddAgainAndEmpty(t *testing.T) {
	d := NewMemoryDeduper(2)
	d.Add("")
	assert.Zero(t, d.Len())
	assert.False(t, d.Has(""))
	d.Add("a")
	d.Add("b")
	d.Add("a") // refreshes a
	d.Add("c")
	assert.True(t, d.Has("a"))
	assert.False(t, d.Has("b"))
	assert.Equal(t, 2, d.Len())
}

func TestMemoryDeduper_Concurrent(t *testing.T) {
	d := NewMemoryDeduper(8)
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			for j := range 100 {
				key := strconv.Itoa((i + j) % 12)
				d.Add(key)
				d.Has(key)
				d.Len()
			}
		})
	}
	wg.Wait()
	assert.Equal(t, 8, d.Len())
}
