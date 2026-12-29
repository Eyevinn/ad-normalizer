package cache

import (
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	"github.com/matryer/is"
)

const ttl = time.Minute

// source counts its loads and returns that count, so a kept value is recognised.
type source struct {
	loads atomic.Int64
	takes time.Duration
}

func (s *source) load() (int64, bool, error) {
	n := s.loads.Add(1)
	time.Sleep(s.takes)
	return n, true, nil
}

func get(t *testing.T, c *Cache[int64], key string, load func() (int64, bool, error)) int64 {
	t.Helper()
	value, err := c.Get(key, load)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestGetKeepsResultForTtl(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		is := is.New(t)
		c, s := New[int64](ttl), &source{}
		is.Equal(get(t, c, "a", s.load), int64(1))
		time.Sleep(ttl - time.Nanosecond)
		is.Equal(get(t, c, "a", s.load), int64(1))
		is.Equal(get(t, c, "b", s.load), int64(2)) // keys are separate
		time.Sleep(time.Nanosecond)
		is.Equal(get(t, c, "a", s.load), int64(3))
	})
}

func TestAgeCountsFromStartOfLoad(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		is := is.New(t)
		c, s := New[int64](ttl), &source{takes: 10 * time.Second}
		is.Equal(get(t, c, "a", s.load), int64(1))
		time.Sleep(ttl - 10*time.Second - time.Nanosecond)
		is.Equal(get(t, c, "a", s.load), int64(1))
		time.Sleep(time.Nanosecond)
		is.Equal(get(t, c, "a", s.load), int64(2))
	})
}

func TestGetDoesNotKeep(t *testing.T) {
	failure := errors.New("failure")
	cases := []struct {
		name string
		keep bool
		err  error
	}{
		{"a result not to keep", false, nil},
		{"an error", true, failure},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			is := is.New(t)
			c := New[int64](ttl)
			loads := int64(0)
			for want := int64(1); want <= 2; want++ {
				got, err := c.Get("a", func() (int64, bool, error) {
					loads++
					return loads, tc.keep, tc.err
				})
				is.Equal(got, want)
				is.Equal(err, tc.err)
			}
			is.Equal(len(c.entries), 0)
			is.Equal(len(c.loading), 0)
		})
	}
}

func TestSimultaneousLookupsShareOneLoad(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		is := is.New(t)
		c, s := New[int64](ttl), &source{takes: time.Second}
		start := time.Now()
		var wg sync.WaitGroup
		for range 50 {
			wg.Go(func() {
				if got := get(t, c, "a", s.load); got != 1 {
					t.Errorf("got load %d, want 1", got)
				}
			})
		}
		synctest.Wait()
		// Another key does not wait for the load of the first one.
		_, _ = c.Get("b", func() (int64, bool, error) { return 0, true, nil })
		is.Equal(time.Since(start), time.Duration(0))
		wg.Wait()
		is.Equal(s.loads.Load(), int64(1))
	})
}

func TestForget(t *testing.T) {
	is := is.New(t)
	c, s := New[int64](ttl), &source{}
	is.Equal(get(t, c, "a", s.load), int64(1))
	is.Equal(get(t, c, "b", s.load), int64(2))
	c.Forget("a")
	is.Equal(get(t, c, "a", s.load), int64(3))
	is.Equal(get(t, c, "b", s.load), int64(2))
}

// A load that started before a write must not hide what was written.
func TestForgetDuringLoad(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		is := is.New(t)
		c := New[string](ttl)
		var wg sync.WaitGroup
		wg.Go(func() {
			got, err := c.Get("a", func() (string, bool, error) {
				time.Sleep(10 * time.Second)
				return "old", true, nil
			})
			is.NoErr(err)
			is.Equal(got, "old")
		})
		time.Sleep(time.Second)
		c.Forget("a")
		load := func() (string, bool, error) {
			time.Sleep(time.Second)
			return "new", true, nil
		}
		got, err := c.Get("a", load) // does not wait for the old load
		is.NoErr(err)
		is.Equal(got, "new")
		is.Equal(len(c.entries), 1)
		wg.Wait() // the old load ends last, and is not kept
		got, err = c.Get("a", func() (string, bool, error) { return "loaded again", true, nil })
		is.NoErr(err)
		is.Equal(got, "new")
	})
}

func TestPanicInLoadReleasesWaiters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		is := is.New(t)
		c := New[int64](ttl)
		var wg sync.WaitGroup
		wg.Go(func() {
			defer func() { is.Equal(recover(), "boom") }()
			_, _ = c.Get("a", func() (int64, bool, error) {
				time.Sleep(time.Second)
				panic("boom")
			})
		})
		synctest.Wait()
		_, err := c.Get("a", func() (int64, bool, error) { return 1, true, nil })
		is.Equal(err, errAborted)
		wg.Wait()
		is.Equal(get(t, c, "a", (&source{}).load), int64(1)) // the key works again
	})
}

func TestEntriesAreBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		is := is.New(t)
		c, s := New[int64](ttl), &source{}
		is.Equal(c.maxEntries, 10_000)
		c.maxEntries = 3
		for i := range 5 {
			get(t, c, strconv.Itoa(i), s.load)
		}
		is.Equal(len(c.entries), 3)
		is.Equal(get(t, c, "0", s.load), int64(1)) // the first ones are kept
		is.Equal(get(t, c, "4", s.load), int64(6)) // the rest are loaded each time

		time.Sleep(ttl)
		is.Equal(get(t, c, "0", s.load), int64(7)) // a full cache still renews what it has
		is.Equal(get(t, c, "0", s.load), int64(7))
		is.Equal(len(c.entries), 3)
	})
}

// Expired entries make room for new ones, but are not searched for on every
// lookup while the cache is full.
func TestFullCacheMakesRoom(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		is := is.New(t)
		c, s := New[int64](ttl), &source{}
		c.maxEntries = 2
		get(t, c, "a", s.load)
		time.Sleep(500 * time.Millisecond)
		get(t, c, "b", s.load)

		time.Sleep(ttl - time.Second)
		is.Equal(get(t, c, "c", s.load), int64(3)) // a sweep, with nothing expired yet
		time.Sleep(time.Second - time.Nanosecond)
		is.Equal(get(t, c, "c", s.load), int64(4)) // both have expired, but it is too soon to sweep again
		is.Equal(get(t, c, "c", s.load), int64(5))
		time.Sleep(time.Nanosecond)
		is.Equal(get(t, c, "c", s.load), int64(6)) // swept and kept
		is.Equal(get(t, c, "c", s.load), int64(6))
		is.Equal(len(c.entries), 1)
	})
}

func TestConcurrentUse(t *testing.T) {
	c := New[int64](time.Millisecond)
	c.maxEntries = 5
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Go(func() {
			for i := range 5_000 {
				n := int64((g + i) % 10)
				key := strconv.FormatInt(n, 10)
				if i%50 == 0 {
					c.Forget(key)
				}
				got, err := c.Get(key, func() (int64, bool, error) { return n, true, nil })
				if err != nil || got != n {
					t.Errorf("key %s: got %d, %v", key, got, err)
				}
			}
		})
	}
	wg.Wait()
}

func BenchmarkGetKept(b *testing.B) {
	c := New[int64](time.Hour)
	load := func() (int64, bool, error) { return 1, true, nil }
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_, _ = c.Get("a", load)
		}
	})
}

// A key that is a part of an ad response must not keep the response in memory,
// neither when it is first kept nor when it replaces an expired one.
func TestKeptKeyIsCopied(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		is := is.New(t)
		c, s := New[int64](ttl), &source{}
		for range 2 {
			response := string([]byte("<MediaFile>https://ads.example.com/a.mp4</MediaFile>"))
			key := response[len("<MediaFile>") : len(response)-len("</MediaFile>")]
			get(t, c, key, s.load)
			is.Equal(len(c.entries), 1)
			for kept := range c.entries {
				is.Equal(kept, key)
				is.True(unsafe.StringData(kept) != unsafe.StringData(key))
			}
			time.Sleep(ttl)
		}
		is.Equal(s.loads.Load(), int64(2))
	})
}
