package store

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Eyevinn/ad-normalizer/internal/structure"
	"github.com/matryer/is"
)

// sharedStore stands in for the Valkey that several instances share.
type sharedStore struct {
	Store
	creatives map[string]structure.TranscodeInfo
	blacklist map[string]bool
	lookups   int
	ttls      []int64
	err       error
	onWrite   func() // called before a write is made
}

func newSharedStore() *sharedStore {
	return &sharedStore{
		creatives: map[string]structure.TranscodeInfo{},
		blacklist: map[string]bool{},
		onWrite:   func() {},
	}
}

func (s *sharedStore) Get(key string) (structure.TranscodeInfo, bool, error) {
	s.lookups++
	info, found := s.creatives[key]
	return info, found, s.err
}

func (s *sharedStore) Set(key string, value structure.TranscodeInfo, ttl ...int64) error {
	s.onWrite()
	s.creatives[key] = value
	s.ttls = ttl
	return s.err
}

func (s *sharedStore) Delete(key string) error {
	s.onWrite()
	delete(s.creatives, key)
	return s.err
}

func (s *sharedStore) InBlackList(value string) (bool, error) {
	s.lookups++
	return s.blacklist[value], s.err
}

func (s *sharedStore) BlackList(value string) error {
	s.onWrite()
	s.blacklist[value] = true
	return s.err
}

func (s *sharedStore) RemoveFromBlackList(value string) error {
	s.onWrite()
	delete(s.blacklist, value)
	return s.err
}

func completed(url string) structure.TranscodeInfo {
	return structure.TranscodeInfo{Url: url, Status: "COMPLETED"}
}

func TestCachedStoreKeepsCompletedCreatives(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		is := is.New(t)
		shared := newSharedStore()
		cached := NewCachedStore(shared, time.Minute)
		shared.creatives["ad"] = completed("first")
		for range 3 {
			info, found, err := cached.Get("ad")
			is.NoErr(err)
			is.True(found)
			is.Equal(info.Url, "first")
		}
		is.Equal(shared.lookups, 1)

		shared.creatives["ad"] = completed("second") // written by another instance
		time.Sleep(time.Minute - time.Nanosecond)
		info, _, _ := cached.Get("ad")
		is.Equal(info.Url, "first")
		time.Sleep(time.Nanosecond)
		info, _, _ = cached.Get("ad")
		is.Equal(info.Url, "second")
		is.Equal(shared.lookups, 2)
	})
}

func TestCachedStoreLooksUpUnfinishedCreativesEveryTime(t *testing.T) {
	is := is.New(t)
	shared := newSharedStore()
	cached := NewCachedStore(shared, time.Minute)

	_, found, err := cached.Get("ad")
	is.NoErr(err)
	is.True(!found)
	for _, status := range []string{"QUEUED", "IN_PROGRESS", "PACKAGING", "COMPLETED"} {
		shared.creatives["ad"] = structure.TranscodeInfo{Status: status} // written by another instance
		info, found, err := cached.Get("ad")
		is.NoErr(err)
		is.True(found)
		is.Equal(info.Status, status)
	}
}

func TestCachedStoreDoesNotKeepErrors(t *testing.T) {
	is := is.New(t)
	shared := newSharedStore()
	cached := NewCachedStore(shared, time.Minute)
	shared.creatives["ad"] = completed("url")
	shared.err = errors.New("valkey is down")

	_, _, err := cached.Get("ad")
	is.Equal(err, shared.err)
	_, err = cached.InBlackList("media")
	is.Equal(err, shared.err)

	shared.err = nil
	shared.blacklist["media"] = true
	_, found, err := cached.Get("ad")
	is.NoErr(err)
	is.True(found)
	blacklisted, err := cached.InBlackList("media")
	is.NoErr(err)
	is.True(blacklisted)
}

func TestCachedStoreSeesItsOwnWrites(t *testing.T) {
	is := is.New(t)
	shared := newSharedStore()
	cached := NewCachedStore(shared, time.Minute)
	shared.creatives["ad"] = completed("first")
	_, _, _ = cached.Get("ad")

	is.NoErr(cached.Set("ad", completed("second"), 42))
	is.Equal(shared.ttls, []int64{42})
	info, _, _ := cached.Get("ad")
	is.Equal(info.Url, "second")

	is.NoErr(cached.Delete("ad"))
	_, found, _ := cached.Get("ad")
	is.True(!found)
}

// A lookup made while a write is on its way must not keep the old value.
func TestCachedStoreLookupDuringWrite(t *testing.T) {
	is := is.New(t)
	shared := newSharedStore()
	cached := NewCachedStore(shared, time.Minute)
	shared.onWrite = func() {
		_, _, _ = cached.Get("ad")
		_, _ = cached.InBlackList("media")
	}
	is.NoErr(cached.Set("ad", completed("first")))
	is.NoErr(cached.Set("ad", completed("second")))
	info, _, _ := cached.Get("ad")
	is.Equal(info.Url, "second")
	is.NoErr(cached.Delete("ad"))
	_, found, _ := cached.Get("ad")
	is.True(!found)

	is.NoErr(cached.BlackList("media"))
	blacklisted, _ := cached.InBlackList("media")
	is.True(blacklisted)
	is.NoErr(cached.RemoveFromBlackList("media"))
	blacklisted, _ = cached.InBlackList("media")
	is.True(!blacklisted)
}

func TestCachedStoreRefresh(t *testing.T) {
	is := is.New(t)
	shared := newSharedStore()
	cached := NewCachedStore(shared, time.Minute)
	shared.creatives["ad"] = completed("first")
	_, _, _ = cached.Get("ad")
	shared.creatives["ad"] = completed("second") // written by another instance

	info, found, err := cached.Refresh("ad")
	is.NoErr(err)
	is.True(found)
	is.Equal(info.Url, "second")
	info, _, _ = cached.Get("ad")
	is.Equal(info.Url, "second")
	is.Equal(shared.lookups, 2) // the refreshed entry is kept
}

func TestCachedStoreBlackList(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		is := is.New(t)
		shared := newSharedStore()
		cached := NewCachedStore(shared, time.Minute)
		check := func(want bool, wantLookups int) {
			t.Helper()
			blacklisted, err := cached.InBlackList("media")
			is.NoErr(err)
			is.Equal(blacklisted, want)
			is.Equal(shared.lookups, wantLookups)
		}
		check(false, 1)
		check(false, 1)
		is.NoErr(cached.BlackList("media")) // a write here is seen at once
		check(true, 2)
		check(true, 2)
		is.NoErr(cached.RemoveFromBlackList("media"))
		check(false, 3)

		shared.blacklist["media"] = true // written by another instance
		time.Sleep(time.Minute - time.Nanosecond)
		check(false, 3)
		time.Sleep(time.Nanosecond)
		check(true, 4)
	})
}

// The rest of the store is passed through to Valkey.
func TestCachedStoreWithValkey(t *testing.T) {
	is := is.New(t)
	valkeyStore, err := NewValkeyStore("redis://" + redisAdress)
	is.NoErr(err)
	cached := NewCachedStore(valkeyStore, time.Minute)
	is.NoErr(cached.Set("cached-key", completed("url")))
	info, found, err := cached.Get("cached-key")
	is.NoErr(err)
	is.True(found)
	is.Equal(info, completed("url"))
	jobs, total, err := cached.List(0, 10)
	is.NoErr(err)
	is.Equal(total, int64(1))
	is.Equal(jobs, []structure.TranscodeInfo{completed("url")})
	is.NoErr(cached.Delete("cached-key"))
	_, found, err = valkeyStore.Get("cached-key")
	is.NoErr(err)
	is.True(!found)
}
