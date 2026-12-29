package store

import (
	"time"

	"github.com/Eyevinn/ad-normalizer/internal/cache"
	"github.com/Eyevinn/ad-normalizer/internal/structure"
)

// CachedStore keeps the two lookups made for every ad in memory: the entry of
// a creative and whether a media URL is blacklisted. Writes made through it are
// seen at once. Writes by other instances are seen when the kept lookup expires.
type CachedStore struct {
	Store
	creatives *cache.Cache[storedCreative]
	blacklist *cache.Cache[bool]
}

type storedCreative struct {
	info  structure.TranscodeInfo
	found bool
}

func NewCachedStore(store Store, ttl time.Duration) *CachedStore {
	return &CachedStore{
		Store:     store,
		creatives: cache.New[storedCreative](ttl),
		blacklist: cache.New[bool](ttl),
	}
}

// Get only keeps completed creatives, so that a creative is served as soon as
// its job is done.
func (cs *CachedStore) Get(key string) (structure.TranscodeInfo, bool, error) {
	creative, err := cs.creatives.Get(key, func() (storedCreative, bool, error) {
		info, found, err := cs.Store.Get(key)
		return storedCreative{info: info, found: found}, info.Status == "COMPLETED", err
	})
	return creative.info, creative.found, err
}

// Refresh is a Get that does not use a kept entry.
func (cs *CachedStore) Refresh(key string) (structure.TranscodeInfo, bool, error) {
	cs.creatives.Forget(key)
	return cs.Get(key)
}

func (cs *CachedStore) Set(key string, value structure.TranscodeInfo, ttl ...int64) error {
	defer cs.creatives.Forget(key)
	return cs.Store.Set(key, value, ttl...)
}

func (cs *CachedStore) Delete(key string) error {
	defer cs.creatives.Forget(key)
	return cs.Store.Delete(key)
}

func (cs *CachedStore) InBlackList(value string) (bool, error) {
	return cs.blacklist.Get(value, func() (bool, bool, error) {
		blacklisted, err := cs.Store.InBlackList(value)
		return blacklisted, true, err
	})
}

func (cs *CachedStore) BlackList(value string) error {
	defer cs.blacklist.Forget(value)
	return cs.Store.BlackList(value)
}

func (cs *CachedStore) RemoveFromBlackList(value string) error {
	defer cs.blacklist.Forget(value)
	return cs.Store.RemoveFromBlackList(value)
}
