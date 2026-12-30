package serve

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Eyevinn/VMAP/vmap"
	"github.com/Eyevinn/ad-normalizer/internal/cache"
	"github.com/Eyevinn/ad-normalizer/internal/config"
	"github.com/Eyevinn/ad-normalizer/internal/encore"
	"github.com/Eyevinn/ad-normalizer/internal/logger"
	"github.com/Eyevinn/ad-normalizer/internal/normalizerMetrics"
	"github.com/Eyevinn/ad-normalizer/internal/store"
	"github.com/Eyevinn/ad-normalizer/internal/structure"
	"github.com/Eyevinn/ad-normalizer/internal/util"
	"github.com/klauspost/compress/gzip"
	"go.opentelemetry.io/otel"
)

const userAgentHeader = "X-Device-User-Agent"
const forwardedForHeader = "X-Forwarded-For"
const preferHeader = "Prefer"
const preferenceAppliedHeader = "Preference-Applied"
const manifestFormatPreference = "manifest-format"
const jobPath = "/jobs"
const blacklistPath = "/blacklist"

// assetCheckTimeout bounds an asset check that other requests may wait for.
const assetCheckTimeout = 10 * time.Second

type API struct {
	valkeyStore      store.Store
	adServerUrl      url.URL
	assetServerUrl   url.URL
	keyField         string
	keyRegex         string
	encoreHandler    encore.EncoreHandler
	client           *http.Client
	jitPackage       bool
	packageQueue     string
	encoreUrl        url.URL
	inFlightTtl      int
	reportKpi        func(normalizerMetrics.AdsHandledEventArguments)
	checkAssetExists func(assetUrl string) bool
	cachedStore      *store.CachedStore // the same store as valkeyStore, or nil if creatives are not cached
	assetChecks      *cache.Cache[bool] // nil if asset checks are not cached
}

func NewAPI(
	valkeyStore store.Store,
	config config.AdNormalizerConfig,
	encoreHandler encore.EncoreHandler,
	client *http.Client,
	kpiReportFunc func(normalizerMetrics.AdsHandledEventArguments),
) *API {
	api := &API{
		valkeyStore:    valkeyStore,
		adServerUrl:    config.AdServerUrl,
		assetServerUrl: config.AssetServerUrl,
		keyField:       config.KeyField,
		keyRegex:       config.KeyRegex,
		encoreHandler:  encoreHandler,
		client:         client,
		jitPackage:     config.JitPackage,
		packageQueue:   config.PackagingQueueName,
		encoreUrl:      config.EncoreUrl,
		inFlightTtl:    config.InFlightTtl,
		reportKpi:      kpiReportFunc,
	}
	api.checkAssetExists = api.assetExists
	if config.AssetCheckCacheTtl > 0 {
		api.assetChecks = cache.New[bool](config.AssetCheckCacheTtl)
		api.checkAssetExists = api.assetExistsCached
	}
	if config.CreativeCacheTtl > 0 {
		api.cachedStore = store.NewCachedStore(valkeyStore, config.CreativeCacheTtl)
		api.valkeyStore = api.cachedStore
	}
	return api
}

type statusResponse struct {
	Jobs        []structure.TranscodeInfo `json:"jobs"`
	Page        int                       `json:"page"`
	Size        int                       `json:"size"`
	Next        string                    `json:"next,omitempty"`
	Prev        string                    `json:"prev,omitempty"`
	TotalAmount int64                     `json:"totalAmount"`
}

func (api *API) HandleJobList(w http.ResponseWriter, r *http.Request) {
	_, span := otel.Tracer("api").Start(r.Context(), "HandleStatus")
	defer span.End()
	var err error
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	query := r.URL.Query()
	page := 0
	size := 10
	if p := query.Get("page"); p != "" {
		page, err = strconv.Atoi(p)
		if err != nil || page < 0 {
			http.Error(w, "Invalid page parameter", http.StatusBadRequest)
			return
		}
	}
	if s := query.Get("size"); s != "" {
		size, err = strconv.Atoi(s)
		if err != nil || size <= 0 || size > 100 {
			http.Error(w, "Invalid size parameter", http.StatusBadRequest)
			return
		}
	}

	var prev, next string
	if page > 0 {
		prev = jobPath + "?page=" + strconv.Itoa(page-1) + "&size=" + strconv.Itoa(size)
	}

	results, cardinality, err := api.valkeyStore.List(page, size)
	if err != nil {
		logger.Error("failed to list jobs", slog.String("error", err.Error()))
		http.Error(w, "Failed to list jobs", http.StatusInternalServerError)
		return
	}

	if len(results) == size {
		next = jobPath + "?page=" + strconv.Itoa(page+1) + "&size=" + strconv.Itoa(size)
	}
	resp := statusResponse{
		Jobs:        results,
		Page:        page,
		Size:        len(results),
		Next:        next,
		Prev:        prev,
		TotalAmount: cardinality,
	}
	// Marshal to JSON and write response
	ret, err := json.Marshal(resp)
	if err != nil {
		logger.Error("failed to marshal jobs", slog.String("error", err.Error()))
		http.Error(w, "Failed to marshal jobs", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(ret)
}

type blacklistRequest struct {
	MediaUrl string `json:"mediaUrl"`
}

type blacklistResponse struct {
	MediaUrls  []string `json:"mediaUrls"`
	Page       int      `json:"page"`
	Size       int      `json:"size"`
	Next       string   `json:"next,omitempty"`
	Prev       string   `json:"prev,omitempty"`
	TotalCount int64    `json:"totalCount"`
}

func readBlacklistRequest(r *http.Request) (blacklistRequest, error) {
	bytes, err := io.ReadAll(r.Body)
	if err != nil {
		return blacklistRequest{}, err
	}
	var blRequest blacklistRequest
	if err := json.Unmarshal(bytes, &blRequest); err != nil {
		return blRequest, err
	}

	return blRequest, nil
}

func (api *API) HandleBlackList(w http.ResponseWriter, r *http.Request) {
	_, span := otel.Tracer("api").Start(r.Context(), "HandleBlackList")
	defer span.End()
	if r.Method != http.MethodPost && r.Method != http.MethodDelete && r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	switch r.Method {
	case http.MethodPost:
		blRequest, err := readBlacklistRequest(r)
		if err != nil {
			logger.Error("failed to read blacklist request", slog.String("error", err.Error()))
			http.Error(w, "Failed to read request body", http.StatusBadRequest)
			return
		}
		err = api.valkeyStore.BlackList(blRequest.MediaUrl)
		if err != nil {
			logger.Error("failed to blacklist media URL",
				slog.String("mediaUrl", blRequest.MediaUrl),
				slog.String("error", err.Error()),
			)
			http.Error(w, "Failed to blacklist media URL", http.StatusInternalServerError)
			return
		}
		logger.Info("blacklisted media URL", slog.String("mediaUrl", blRequest.MediaUrl))
		w.WriteHeader(http.StatusNoContent)

	case http.MethodDelete:
		blRequest, err := readBlacklistRequest(r)
		if err != nil {
			logger.Error("failed to read blacklist request", slog.String("error", err.Error()))
			http.Error(w, "Failed to read request body", http.StatusBadRequest)
			return
		}
		err = api.valkeyStore.RemoveFromBlackList(blRequest.MediaUrl)
		if err != nil {
			logger.Error("failed to unblacklist media URL",
				slog.String("mediaUrl", blRequest.MediaUrl),
				slog.String("error", err.Error()),
			)
			http.Error(w, "Failed to unblacklist media URL", http.StatusInternalServerError)
			return
		}
		logger.Info("unblacklisted media URL", slog.String("mediaUrl", blRequest.MediaUrl))
		w.WriteHeader(http.StatusNoContent)
	case http.MethodGet:
		query := r.URL.Query()
		page := 0
		size := 10
		if p := query.Get("page"); p != "" {
			page, err := strconv.Atoi(p)
			if err != nil || page < 0 {
				http.Error(w, "Invalid page parameter", http.StatusBadRequest)
				return
			}
		}
		if s := query.Get("size"); s != "" {
			size, err := strconv.Atoi(s)
			if err != nil || size <= 0 || size > 100 {
				http.Error(w, "Invalid size parameter", http.StatusBadRequest)
				return
			}
		}
		var prev, next string
		if page > 0 {
			prev = blacklistPath + "?page=" + strconv.Itoa(page-1) + "&size=" + strconv.Itoa(size)
		}

		results, cardinality, err := api.valkeyStore.GetBlackList(page, size)
		if err != nil {
			logger.Error("failed to list jobs", slog.String("error", err.Error()))
			http.Error(w, "Failed to list jobs", http.StatusInternalServerError)
			return
		}

		if len(results) == size {
			next = blacklistPath + "?page=" + strconv.Itoa(page+1) + "&size=" + strconv.Itoa(size)
		}
		resp := blacklistResponse{
			MediaUrls:  results,
			Page:       page,
			Size:       len(results),
			Next:       next,
			Prev:       prev,
			TotalCount: cardinality,
		}
		ret, err := json.Marshal(resp)
		if err != nil {
			logger.Error("failed to marshal blacklist", slog.String("error", err.Error()))
			http.Error(w, "Failed to marshal blacklist", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(ret)
	}
}

func (api *API) HandleVmap(w http.ResponseWriter, r *http.Request) {
	ctx, span := otel.Tracer("api").Start(r.Context(), "HandleVmap")
	vmapData := vmap.VMAP{}
	manifestFormat, preferenceApplied := requestedManifestFormat(r)
	logger.Debug("Handling VMAP request", slog.String("path", r.URL.Path))
	byteResponse, subdomain, err := api.makeAdServerRequest(r, ctx)
	if err != nil {
		logger.Error("failed to fetch VMAP data", slog.String("error", err.Error()))
		var adServerErr structure.AdServerError
		if errors.As(err, &adServerErr) {
			logger.Error("ad server error",
				slog.Int("statusCode", adServerErr.StatusCode),
				slog.String("error", adServerErr.Message),
			)
			http.Error(w, adServerErr.Message, adServerErr.StatusCode)
			return
		} else {
			logger.Error("error fetching VMAP data", slog.String("error", err.Error()))

			http.Error(w, "Failed to fetch VMAP data", http.StatusInternalServerError)
			return
		}
	}

	vmapData, err = vmap.DecodeVmapScan(byteResponse)
	span.AddEvent("Decoded VMAP data")
	if err != nil {
		logger.Error("failed to decode VMAP data", slog.String("error", err.Error()))
		http.Error(w, "Failed to decode VMAP data", http.StatusInternalServerError)
		return
	}
	if err := api.processVmap(&vmapData, subdomain, manifestFormat); err != nil {
		logger.Error("failed to process VMAP data", slog.String("error", err.Error()))
		http.Error(w, "Failed to process VMAP data", http.StatusInternalServerError)
		return
	}
	span.AddEvent("Processed VMAP data")
	serializedVmap, err := vmap.MarshalVmap(&vmapData)
	if err != nil {
		logger.Error("failed to marshal VMAP data", slog.String("error", err.Error()))
		http.Error(w, "Failed to marshal VMAP data", http.StatusInternalServerError)
		return
	}
	span.AddEvent("Serialized VMAP data")
	w.Header().Set("Content-Type", "application/xml")
	setManifestPreferenceHeaders(w, manifestFormat, preferenceApplied)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(serializedVmap)
	span.End()
}

func (api *API) HandleVast(w http.ResponseWriter, r *http.Request) {
	ctx, span := otel.Tracer("api").Start(r.Context(), "HandleVast")

	vastData := vmap.VAST{}
	logger.Debug("Handling VAST request", slog.String("path", r.URL.Path))
	qp := r.URL.Query()
	fillerUrl := qp.Get("filler")
	manifestFormat, preferenceApplied := requestedManifestFormat(r)
	responseBody, subdomain, err := api.makeAdServerRequest(r, ctx)
	if err != nil {
		logger.Error("failed to fetch VAST data", slog.String("error", err.Error()))
		http.Error(w, "Failed to fetch VAST data", http.StatusInternalServerError)
		return
	}
	vastData, err = vmap.DecodeVastScan(responseBody)
	span.AddEvent("Decoded VAST data")
	if err != nil {
		logger.Error("failed to decode VAST data",
			slog.String("error", err.Error()),
			slog.String("responseBody", string(responseBody)),
		)
		http.Error(w, "Failed to decode VAST data", http.StatusInternalServerError)
		return
	}
	logger.Debug("Decoded VAST data", slog.Int("adCount", len(vastData.Ad)))
	if fillerUrl != "" {
		logger.Debug("Adding filler to the end of the VAST",
			slog.String("fillerUrl", fillerUrl),
		)
		vastData.Ad = append(vastData.Ad, util.CreateFillerAd(fillerUrl, len(vastData.Ad)+1))
	}
	api.findMissingAndDispatchJobs(&vastData, subdomain, manifestFormat)
	var serializedVast []byte
	requestedContentType := r.Header.Get("Accept")
	if requestedContentType == "application/json" {
		span.AddEvent("Processing VAST data for JSON response")
		assetDescriptors := util.ConvertToAssetDescriptionSlice(&vastData)
		span.AddEvent("Converted VAST data to asset descriptions")
		serializedVast, err = json.Marshal(assetDescriptors)
		if err != nil {
			logger.Error("failed to marshal VAST data to JSON", slog.String("error", err.Error()))
			http.Error(w, "Failed to marshal VAST data to JSON", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
	} else {
		span.AddEvent("Processed VAST data")
		serializedVast, err = vmap.MarshalVast(&vastData)
		span.AddEvent("Serialized VAST data")
		if err != nil {
			logger.Error("failed to marshal VAST data", slog.String("error", err.Error()))
			http.Error(w, "Failed to marshal VAST data", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/xml")
	}
	setManifestPreferenceHeaders(w, manifestFormat, preferenceApplied)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(serializedVast)
	span.End()
}

// Makes a request to the ad server and returns the response body.
// In the form of a byte slice. It's up to the caller to decode it as needed.
// If the response is gzipped, it will decompress it.
func (api *API) makeAdServerRequest(r *http.Request, ctx context.Context) ([]byte, string, error) {
	_, span := otel.Tracer("api").Start(ctx, "makeAdServerRequest")
	defer span.End()
	newUrl := api.adServerUrl
	subdomain := ""
	for k := range r.URL.Query() {
		if strings.ToLower(k) == "subdomain" {
			subdomain = r.URL.Query().Get(k)
		}
	}
	if subdomain != "" {
		logger.Debug("Replacing subdomain in URL",
			slog.String("subdomain", subdomain),
			slog.String("originalUrl", newUrl.String()),
		)
		newUrl = util.ReplaceSubdomain(newUrl, subdomain)
		logger.Debug("New URL after subdomain replacement", slog.String("newUrl", newUrl.String()))
	}
	adServerReq, err := http.NewRequest(
		"GET",
		newUrl.String(),
		nil,
	)
	if err != nil {
		logger.Error("failed to create ad server request",
			slog.String("error", err.Error()),
		)
		return nil, subdomain, err
	}
	span.AddEvent("Created ad server request")
	setupHeaders(r, adServerReq)
	span.AddEvent("Done setting up headers and query parameters")
	logger.Debug("Making ad server request", slog.String("url", adServerReq.URL.String()))
	response, err := api.client.Do(adServerReq)
	if err != nil {
		logger.Error("failed to fetch ad server data", slog.String("error", err.Error()))
		return nil, subdomain, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		logger.Error("failed to fetch ad server data", slog.Int("statusCode", response.StatusCode))
		return nil, subdomain, structure.AdServerError{
			StatusCode: response.StatusCode,
			Message:    "Failed to fetch ad server data",
		}
	}
	span.AddEvent("Received response from ad server")
	var responseBody []byte
	if response.Header.Get("Content-Encoding") == "gzip" {
		// Handle gzip decompression if necessary
		responseBody, err = decompressGzip(response.Body)
		if err != nil {
			logger.Error("failed to decompress gzip response", slog.String("error", err.Error()))
			return nil, subdomain, err
		}
		span.AddEvent("Decompressed gzip response")
	} else {
		responseBody, err = io.ReadAll(response.Body)
		if err != nil {
			logger.Error("failed to read response body", slog.String("error", err.Error()))
			return nil, subdomain, err
		}
	}
	return responseBody, subdomain, nil
}

func (api *API) processVmap(
	vmapData *vmap.VMAP,
	subdomain string,
	manifestFormat structure.ManifestFormat,
) error {
	breakWg := &sync.WaitGroup{}
	for _, adBreak := range vmapData.AdBreaks {
		logger.Debug("Processing ad break", slog.String("breakId", adBreak.Id))
		if adBreak.AdSource.VASTData.VAST != nil {
			breakWg.Add(1)
			go func(breakId string, vastData *vmap.VAST) {
				defer breakWg.Done()
				// The recovery middleware does not see a panic in this goroutine,
				// which would stop the whole service.
				defer func() {
					if err := recover(); err != nil {
						logger.Error("There was a panic in an ad break",
							slog.String("breakId", breakId),
							slog.Any("message", err),
							slog.String("stack", string(debug.Stack())),
						)
						// Leave the break empty rather than serve ads that are not transcoded.
						vastData.Ad = nil
					}
				}()
				api.findMissingAndDispatchJobs(vastData, subdomain, manifestFormat)
			}(adBreak.Id, adBreak.AdSource.VASTData.VAST)
		}
	}
	breakWg.Wait()
	return nil
}

func (api *API) dispatchJobs(missingCreatives map[string]structure.ManifestAsset) {
	// No need to wait for the goroutines to finish
	// Since the creatives won't be used in this response anyway
	for _, creative := range missingCreatives {
		go func(creative *structure.ManifestAsset) {
			encoreJob, err := api.encoreHandler.CreateJob(creative)
			if err != nil {
				logger.Error("failed to create encore job",
					slog.String("error", err.Error()),
					slog.String("creativeId", creative.CreativeId),
				)
				return
			}
			logger.Debug("created encore job",
				slog.String("creativeId", creative.CreativeId),
				slog.String("jobId", encoreJob.Id),
			)
			if err := api.valkeyStore.Set(creative.CreativeId, structure.TranscodeInfo{
				Url:        creative.MasterPlaylistUrl,
				Status:     "QUEUED",
				Source:     creative.MasterPlaylistUrl,
				LastUpdate: time.Now().Unix(),
			}, int64(api.inFlightTtl)); err != nil {
				logger.Error("failed to write QUEUED marker to cache",
					slog.String("creativeId", creative.CreativeId),
					slog.String("error", err.Error()),
				)
			}
		}(&creative)
	}
}

func (api *API) findMissingAndDispatchJobs(
	vast *vmap.VAST,
	subdomain string,
	manifestFormat structure.ManifestFormat,
) {
	logger.Debug("Finding missing creatives in VAST", slog.Int("adCount", len(vast.Ad)))
	creatives, leftOut := util.GetCreatives(vast, api.keyField, api.keyRegex)
	if leftOut > 0 {
		logger.Warn("left out ads without a usable linear creative",
			slog.Int("leftOut", leftOut),
			slog.Int("adCount", len(vast.Ad)),
			slog.String("subdomain", subdomain),
		)
	}
	found, missing, filteredOut := api.partitionCreatives(creatives, manifestFormat)
	logger.Debug("partitioned creatives", slog.Int("found", len(found)), slog.Int("missing", len(missing)))

	api.dispatchJobs(missing)

	api.reportKpi(normalizerMetrics.AdsHandledEventArguments{
		Subdomain:   subdomain,
		BrokenAds:   filteredOut + leftOut,
		IngestedAds: len(missing),
		ServedAds:   len(found),
	})

	// TODO: Error handling
	_ = util.ReplaceMediaFiles(
		vast,
		found,
		api.keyRegex,
		api.keyField,
		manifestFormat,
	)

}

// Same as findMissingAndDispatchJobs but for JSON requests, since the original is built around VAST
// Returns an int representing the number of missing creatives that jobs will be created for
func (api *API) findMissingAndDispatchJobsJson(request *preIngestCreativeRequest) int {
	logger.Debug("Finding missing creatives in pre-ingest request", slog.Int("mediaUrlCount", len(request.MediaUrls)))
	// convert to ManifestAsset
	creatives := util.MakeCreatives(request.MediaUrls)
	found, missing, _ := api.partitionCreatives(creatives, structure.ManifestFormatHLS)
	logger.Debug("partitioned creatives", slog.Int("found", len(found)), slog.Int("missing", len(missing)))
	api.dispatchJobs(missing)
	return len(missing)
}

// TODO: Return amt blacklisted as well
func (api *API) partitionCreatives(
	creatives map[string]structure.ManifestAsset,
	manifestFormat structure.ManifestFormat,
) (map[string]structure.ManifestAsset, map[string]structure.ManifestAsset, int) {
	found := make(map[string]structure.ManifestAsset, len(creatives))
	missing := make(map[string]structure.ManifestAsset, len(creatives))
	logger.Debug("partioning creatives", slog.Int("totalCreatives", len(creatives)))
	filteredOut := 0
	for _, creative := range creatives {
		transcodeInfo, urlFound, err := api.valkeyStore.Get(creative.CreativeId)
		if err != nil {
			logger.Error("failed to get creative from store",
				slog.String("error", err.Error()),
				slog.String("creativeId", creative.CreativeId),
			)
			continue
		}
		if blacklisted, _ := api.valkeyStore.InBlackList(creative.MasterPlaylistUrl); blacklisted {
			logger.Debug("creative is in blacklist, skipping",
				slog.String("creativeId", creative.CreativeId),
				slog.String("masterPlaylistUrl", creative.MasterPlaylistUrl),
			)
			filteredOut++
			continue
		}
		assetGone := urlFound && transcodeInfo.Status == "COMPLETED" && !api.checkAssetExists(transcodeInfo.Url)
		if assetGone && api.cachedStore != nil {
			transcodeInfo, urlFound, assetGone, err = api.recheckCreative(creative.CreativeId, transcodeInfo.Url)
			if err != nil {
				logger.Error("failed to get creative from store",
					slog.String("error", err.Error()),
					slog.String("creativeId", creative.CreativeId),
				)
				continue
			}
		}
		if urlFound {
			if transcodeInfo.Status == "COMPLETED" {
				if !assetGone {
					found[creative.CreativeId] = structure.ManifestAsset{
						CreativeId:        creative.CreativeId,
						MasterPlaylistUrl: structure.ManifestUrlForFormat(transcodeInfo.Url, manifestFormat),
						Source:            transcodeInfo.Source,
					}
				} else {
					// Asset no longer exists at the cached URL — evict the key so the
					// creative is re-transcoded on the next request.
					if err := api.valkeyStore.Delete(creative.CreativeId); err != nil {
						logger.Error("failed to delete stale cache entry",
							slog.String("creativeId", creative.CreativeId),
							slog.String("url", transcodeInfo.Url),
							slog.String("error", err.Error()),
						)
					} else {
						logger.Info("evicted stale cache entry (asset 404)",
							slog.String("creativeId", creative.CreativeId),
							slog.String("url", transcodeInfo.Url),
						)
					}
					missing[creative.CreativeId] = structure.ManifestAsset{
						CreativeId:        creative.CreativeId,
						MasterPlaylistUrl: creative.MasterPlaylistUrl,
						Source:            creative.MasterPlaylistUrl,
					}
				}
			}
		} else {
			if util.CreativeIdTooLong(creative.CreativeId) {
				logger.Warn("creative id too long to transcode, blacklisting media URL",
					slog.String("creativeId", creative.CreativeId),
					slog.String("masterPlaylistUrl", creative.MasterPlaylistUrl),
				)
				if err := api.valkeyStore.BlackList(creative.MasterPlaylistUrl); err != nil {
					logger.Error("failed to blacklist media URL",
						slog.String("error", err.Error()),
						slog.String("masterPlaylistUrl", creative.MasterPlaylistUrl),
					)
				}
				filteredOut++
				continue
			}
			missing[creative.CreativeId] = structure.ManifestAsset{
				CreativeId:        creative.CreativeId,
				MasterPlaylistUrl: creative.MasterPlaylistUrl,
				Source:            transcodeInfo.Source,
			}
		}
	}
	return found, missing, filteredOut
}

// recheckCreative looks past the cache for a creative whose asset is gone.
// Another instance may have replaced the entry since it was cached here, and
// the new entry must not be evicted.
func (api *API) recheckCreative(
	creativeId string,
	goneUrl string,
) (info structure.TranscodeInfo, found bool, assetGone bool, err error) {
	info, found, err = api.cachedStore.Refresh(creativeId)
	if err != nil || info.Status != "COMPLETED" {
		return info, found, false, err
	}
	return info, found, info.Url == goneUrl || !api.checkAssetExists(info.Url), nil
}

// assetExists checks whether the master playlist URL still resolves to a live
// asset. It issues a GET request and returns false only on a definitive 404.
// Any other error (network failure, 5xx, timeout) is treated as "assume still
// alive" so that a transient asset-server problem does not wipe the cache.
func (api *API) assetExists(assetUrl string) bool {
	exists, _ := api.checkAsset(context.Background(), assetUrl)
	return exists
}

// assetExistsCached is assetExists with confirmed assets kept in memory. A 404
// or a failed check is not kept, so those assets are checked on every request.
func (api *API) assetExistsCached(assetUrl string) bool {
	exists, err := api.assetChecks.Get(assetUrl, func() (bool, bool, error) {
		ctx, cancel := context.WithTimeout(context.Background(), assetCheckTimeout)
		defer cancel()
		exists, confirmed := api.checkAsset(ctx, assetUrl)
		return exists, confirmed, nil
	})
	return exists || err != nil
}

// checkAsset also reports whether the asset server confirmed that the asset
// exists, rather than failed to answer.
func (api *API) checkAsset(ctx context.Context, assetUrl string) (exists bool, confirmed bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, assetUrl, nil)
	var resp *http.Response
	if err == nil {
		resp, err = api.client.Do(req)
	}
	if err != nil {
		logger.Warn("asset existence check failed (assuming alive)",
			slog.String("url", assetUrl),
			slog.String("error", err.Error()),
		)
		return true, false
	}
	defer resp.Body.Close()
	// Drain body so the connection can be reused.
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode == http.StatusNotFound {
		logger.Warn("asset existence check returned 404",
			slog.String("url", assetUrl),
		)
		return false, false
	}
	return true, resp.StatusCode == http.StatusOK
}

type preIngestCreativeRequest struct {
	MediaUrls []string `json:"mediaUrls"`
}

type preIngestCreativeResponse struct {
	NotYetProcessed int `json:"notYetProcessed"`
}

func (api *API) HandlePreIngestCreatives(w http.ResponseWriter, r *http.Request) {
	_, span := otel.Tracer("api").Start(r.Context(), "PreIngestCreatives")
	defer span.End()
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	piRequest, err := readPreIngestRequest(r)
	if err != nil {
		logger.Error("failed to read request body", slog.String("error", err.Error()))
		http.Error(w, "Failed to read request body", http.StatusBadRequest)
		return
	}
	logger.Info("Received pre-ingest request", slog.Int("amount", len(piRequest.MediaUrls)))
	amtMissing := api.findMissingAndDispatchJobsJson(&piRequest)
	resp := preIngestCreativeResponse{
		NotYetProcessed: amtMissing,
	}
	logger.Info("Dispatched transcoding jobs for pre-ingest request", slog.Int("amount", amtMissing))
	ret, err := json.Marshal(resp)
	if err != nil {
		logger.Error("failed to marshal response", slog.String("error", err.Error()))
		http.Error(w, "Failed to marshal response", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(ret)
	span.End()
}

func readPreIngestRequest(r *http.Request) (preIngestCreativeRequest, error) {
	bytes, err := io.ReadAll(r.Body)
	if err != nil {
		return preIngestCreativeRequest{}, err
	}
	var piRequest preIngestCreativeRequest
	if err := json.Unmarshal(bytes, &piRequest); err != nil {
		return piRequest, err
	}

	return piRequest, nil
}

func requestedManifestFormat(r *http.Request) (structure.ManifestFormat, bool) {
	for _, headerValue := range r.Header.Values(preferHeader) {
		for _, preference := range strings.Split(headerValue, ",") {
			key, value, found := strings.Cut(strings.TrimSpace(preference), "=")
			if !found || !strings.EqualFold(strings.TrimSpace(key), manifestFormatPreference) {
				continue
			}
			value = strings.TrimSpace(value)
			value, _, _ = strings.Cut(value, ";")
			value = strings.Trim(strings.TrimSpace(value), `"`)
			switch strings.ToLower(value) {
			case string(structure.ManifestFormatHLS), "application/vnd.apple.mpegurl", "application/x-mpegurl", "hls":
				return structure.ManifestFormatHLS, true
			case string(structure.ManifestFormatDASH), "dash+xml", "application/dash+xml", "mpd":
				return structure.ManifestFormatDASH, true
			}
		}
	}
	return structure.ManifestFormatHLS, false
}

func setManifestPreferenceHeaders(
	w http.ResponseWriter,
	manifestFormat structure.ManifestFormat,
	preferenceApplied bool,
) {
	if preferenceApplied {
		w.Header().Set(
			preferenceAppliedHeader,
			manifestFormatPreference+"="+manifestFormat.PreferValue(),
		)
	}
	addVaryHeader(w.Header(), preferHeader)
}

func addVaryHeader(header http.Header, value string) {
	for _, currentValue := range strings.Split(header.Get("Vary"), ",") {
		if strings.EqualFold(strings.TrimSpace(currentValue), value) {
			return
		}
	}
	if header.Get("Vary") == "" {
		header.Set("Vary", value)
		return
	}
	header.Set("Vary", header.Get("Vary")+", "+value)
}

func decompressGzip(body io.Reader) ([]byte, error) {
	zr, err := gzip.NewReader(body)
	if err != nil {
		return []byte{}, err
	}
	defer func() { _ = zr.Close() }()
	output, err := io.ReadAll(zr)
	if err != nil {
		return []byte{}, err
	}
	return output, nil
}

func setupHeaders(ir *http.Request, or *http.Request) {
	deviceUserAgent := ir.Header.Get(userAgentHeader)
	forwardedFor := ir.Header.Get(forwardedForHeader)
	or.Header.Add("User-Agent", "eyevinn/ad-normalizer")
	if deviceUserAgent != "" {
		or.Header.Add(userAgentHeader, deviceUserAgent)
	}
	or.Header.Add(forwardedForHeader, forwardedFor)
	or.Header.Add("Accept", "application/xml")
	or.Header.Add("Accept-Encoding", "gzip")
	// Copy query parameters from the incoming request to the outgoing request
	query := or.URL.Query()
	for k, v := range ir.URL.Query() {
		if strings.ToLower(k) == "subdomain" {
			continue
		}
		for _, val := range v {
			query.Add(k, val)
		}
	}
	or.URL.RawQuery = query.Encode()
}
