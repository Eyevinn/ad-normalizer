package serve

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Eyevinn/ad-normalizer/internal/config"
	"github.com/Eyevinn/ad-normalizer/internal/structure"
	"github.com/matryer/is"
)

const (
	cacheTestId    = "creative"
	cacheTestMedia = "https://ads.example.com/creative.mp4"
)

// assetServer answers asset checks with a status per path, 200 by default.
type assetServer struct {
	*httptest.Server
	mu       sync.Mutex
	statuses map[string]int
	checks   atomic.Int64
	delay    time.Duration
}

func newAssetServer(t *testing.T) *assetServer {
	s := &assetServer{statuses: map[string]int{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.checks.Add(1)
		time.Sleep(s.delay)
		s.mu.Lock()
		defer s.mu.Unlock()
		if status, ok := s.statuses[r.URL.Path]; ok {
			w.WriteHeader(status)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *assetServer) setStatus(path string, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.statuses[path] = status
}

func cachingApi(assetCheckTtl time.Duration, creativeTtl time.Duration) (*API, *StoreStub) {
	storeStub := &StoreStub{mockStore: make(map[string]structure.TranscodeInfo)}
	assetServerUrl, _ := url.Parse("https://asset-server.example.com")
	return NewAPI(
		storeStub,
		config.AdNormalizerConfig{
			AssetServerUrl:     *assetServerUrl,
			AssetCheckCacheTtl: assetCheckTtl,
			CreativeCacheTtl:   creativeTtl,
		},
		&EncoreHandlerStub{},
		&http.Client{},
		storeStub.kpiReport,
	), storeStub
}

// partition returns the URL that the test creative is served with, or "", and
// whether it is to be transcoded.
func partition(api *API) (servedUrl string, missing bool) {
	found, missingCreatives, _ := api.partitionCreatives(map[string]structure.ManifestAsset{
		cacheTestId: {CreativeId: cacheTestId, MasterPlaylistUrl: cacheTestMedia},
	}, structure.ManifestFormatHLS)
	return found[cacheTestId].MasterPlaylistUrl, len(missingCreatives) == 1
}

func TestLookupCaches(t *testing.T) {
	cases := []struct {
		name          string
		assetCheckTtl time.Duration
		creativeTtl   time.Duration
		wantChecks    int64
		wantGets      int
	}{
		{"off", 0, 0, 3, 3},
		{"asset checks", time.Hour, 0, 1, 3},
		{"creatives", 0, time.Hour, 3, 1},
		{"both", time.Hour, time.Hour, 1, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			is := is.New(t)
			assets := newAssetServer(t)
			api, storeStub := cachingApi(c.assetCheckTtl, c.creativeTtl)
			is.Equal(api.assetChecks != nil, c.assetCheckTtl > 0)
			is.Equal(api.cachedStore != nil, c.creativeTtl > 0)
			assetUrl := assets.URL + "/index.m3u8"
			storeStub.mockStore[cacheTestId] = structure.TranscodeInfo{Url: assetUrl, Status: "COMPLETED"}
			for range 3 {
				servedUrl, missing := partition(api)
				is.Equal(servedUrl, assetUrl)
				is.True(!missing)
			}
			is.Equal(assets.checks.Load(), c.wantChecks)
			is.Equal(storeStub.gets, c.wantGets)
		})
	}
}

// The blacklist endpoint has effect at once on the instance that it is sent to.
func TestBlackListedCreativeIsNotServedFromCache(t *testing.T) {
	is := is.New(t)
	assets := newAssetServer(t)
	api, storeStub := cachingApi(time.Hour, time.Hour)
	assetUrl := assets.URL + "/index.m3u8"
	storeStub.mockStore[cacheTestId] = structure.TranscodeInfo{Url: assetUrl, Status: "COMPLETED"}
	servedUrl, _ := partition(api)
	is.Equal(servedUrl, assetUrl)

	is.NoErr(api.valkeyStore.BlackList(cacheTestMedia))
	servedUrl, missing := partition(api)
	is.Equal(servedUrl, "")
	is.True(!missing)

	is.NoErr(api.valkeyStore.RemoveFromBlackList(cacheTestMedia))
	servedUrl, _ = partition(api)
	is.Equal(servedUrl, assetUrl)
}

func TestUnfinishedCreativeHasNoAssetCheck(t *testing.T) {
	is := is.New(t)
	assets := newAssetServer(t)
	api, storeStub := cachingApi(time.Hour, time.Hour)
	storeStub.mockStore[cacheTestId] = structure.TranscodeInfo{Url: assets.URL + "/index.m3u8", Status: "PACKAGING"}
	servedUrl, missing := partition(api)
	is.Equal(servedUrl, "")
	is.True(!missing)
	is.Equal(assets.checks.Load(), int64(0))
}

func TestAssetCheckKeepsOnlyConfirmedAssets(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		wantExists bool
		wantChecks int64
	}{
		{"found", http.StatusOK, true, 1},
		{"not found", http.StatusNotFound, false, 2},
		{"forbidden", http.StatusForbidden, true, 2},
		{"server error", http.StatusServiceUnavailable, true, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			is := is.New(t)
			assets := newAssetServer(t)
			assets.setStatus("/index.m3u8", c.status)
			api, _ := cachingApi(time.Hour, 0)
			for range 2 {
				is.Equal(api.checkAssetExists(assets.URL+"/index.m3u8"), c.wantExists)
				// Without the cache, the answer is the same.
				is.Equal(api.assetExists(assets.URL+"/index.m3u8"), c.wantExists)
			}
			is.Equal(assets.checks.Load(), c.wantChecks+2)
		})
	}
	t.Run("no answer", func(t *testing.T) {
		is := is.New(t)
		assets := newAssetServer(t)
		api, _ := cachingApi(time.Hour, 0)
		assetUrl := assets.URL + "/index.m3u8"
		assets.Close()
		is.True(api.checkAssetExists(assetUrl))
		is.True(api.checkAssetExists(":not a url"))
	})
}

func TestSimultaneousRequestsShareOneAssetCheck(t *testing.T) {
	is := is.New(t)
	assets := newAssetServer(t)
	assets.delay = 200 * time.Millisecond
	api, _ := cachingApi(time.Hour, 0)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if !api.checkAssetExists(assets.URL + "/index.m3u8") {
				t.Error("got asset gone, want asset found")
			}
		})
	}
	wg.Wait()
	is.Equal(assets.checks.Load(), int64(1))
}

// roundTripper answers without a network, so that a test can use a fake clock.
type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A slow asset server must not hold up the requests that share a check.
func TestAssetCheckTimesOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		is := is.New(t)
		api, _ := cachingApi(time.Hour, 0)
		checks := 0
		api.client = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
			checks++
			<-r.Context().Done()
			return nil, r.Context().Err()
		})}
		start := time.Now()
		is.True(api.checkAssetExists("https://assets.example.com/index.m3u8"))
		is.Equal(time.Since(start), 10*time.Second)
		is.True(api.checkAssetExists("https://assets.example.com/index.m3u8"))
		is.Equal(checks, 2) // the first answer was not kept
	})
}

// Without the cache, a request waits for as long as the asset server takes.
func TestAssetCheckWithoutCacheHasNoTimeout(t *testing.T) {
	is := is.New(t)
	api, _ := cachingApi(0, time.Hour)
	checks := 0
	api.client = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
		checks++
		_, hasDeadline := r.Context().Deadline()
		is.True(!hasDeadline)
		return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody}, nil
	})}
	is.True(!api.checkAssetExists("https://assets.example.com/index.m3u8"))
	is.Equal(checks, 1)
}

// An unexpected failure of the shared check does not evict the creative.
func TestAssetCheckPanics(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		is := is.New(t)
		api, _ := cachingApi(time.Hour, 0)
		api.client = &http.Client{Transport: roundTripper(func(*http.Request) (*http.Response, error) {
			time.Sleep(time.Second)
			panic("boom")
		})}
		go func() {
			defer func() { _ = recover() }()
			api.checkAssetExists("https://assets.example.com/index.m3u8")
		}()
		synctest.Wait()
		is.True(api.checkAssetExists("https://assets.example.com/index.m3u8"))
	})
}

// Another instance has done something with the creative after it was cached
// here, and the cached asset is gone.
func TestGoneAssetIsLookedUpAgain(t *testing.T) {
	const otherMedia = "/new/index.m3u8"
	cases := []struct {
		name        string
		stored      *structure.TranscodeInfo // Url is a path on the asset server
		wantServed  string
		wantMissing bool
		wantDeletes int
		wantChecks  int64
	}{
		{"replaced", &structure.TranscodeInfo{Url: otherMedia, Status: "COMPLETED"}, otherMedia, false, 0, 2},
		{"replaced and gone", &structure.TranscodeInfo{Url: "/gone.m3u8", Status: "COMPLETED"}, "", true, 1, 2},
		{"being transcoded", &structure.TranscodeInfo{Status: "QUEUED"}, "", false, 0, 1},
		{"evicted", nil, "", true, 0, 1},
		{"not changed", &structure.TranscodeInfo{Url: "/old/index.m3u8", Status: "COMPLETED"}, "", true, 1, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			is := is.New(t)
			assets := newAssetServer(t)
			assets.setStatus("/gone.m3u8", http.StatusNotFound)
			api, storeStub := cachingApi(0, time.Hour)
			oldUrl := assets.URL + "/old/index.m3u8"
			storeStub.mockStore[cacheTestId] = structure.TranscodeInfo{Url: oldUrl, Status: "COMPLETED"}
			servedUrl, _ := partition(api)
			is.Equal(servedUrl, oldUrl)

			assets.setStatus("/old/index.m3u8", http.StatusNotFound)
			assets.checks.Store(0)
			delete(storeStub.mockStore, cacheTestId)
			if c.stored != nil {
				stored := *c.stored
				stored.Url = assets.URL + stored.Url
				storeStub.mockStore[cacheTestId] = stored
			}
			wantServed := c.wantServed
			if wantServed != "" {
				wantServed = assets.URL + wantServed
			}
			servedUrl, missing := partition(api)
			is.Equal(servedUrl, wantServed)
			is.Equal(missing, c.wantMissing)
			is.Equal(storeStub.deletes, c.wantDeletes)
			is.Equal(assets.checks.Load(), c.wantChecks)
		})
	}
}

type failingStore struct {
	*StoreStub
	err error
}

func (s *failingStore) Get(key string) (structure.TranscodeInfo, bool, error) {
	info, found, _ := s.StoreStub.Get(key)
	return info, found, s.err
}

// Without an answer from Valkey, nothing is evicted or transcoded again.
func TestGoneAssetWhenLookupFails(t *testing.T) {
	is := is.New(t)
	assets := newAssetServer(t)
	failing := &failingStore{StoreStub: &StoreStub{mockStore: make(map[string]structure.TranscodeInfo)}}
	api := NewAPI(
		failing,
		config.AdNormalizerConfig{CreativeCacheTtl: time.Hour},
		&EncoreHandlerStub{},
		&http.Client{},
		failing.kpiReport,
	)
	failing.mockStore[cacheTestId] = structure.TranscodeInfo{Url: assets.URL + "/index.m3u8", Status: "COMPLETED"}
	servedUrl, _ := partition(api)
	is.Equal(servedUrl, assets.URL+"/index.m3u8")

	assets.setStatus("/index.m3u8", http.StatusNotFound)
	failing.err = errors.New("valkey is down")
	servedUrl, missing := partition(api)
	is.Equal(servedUrl, "")
	is.True(!missing)
	is.Equal(failing.deletes, 0)
}
