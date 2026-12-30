package util

import (
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/Eyevinn/VMAP/vmap"
	"github.com/Eyevinn/ad-normalizer/internal/logger"
	"github.com/Eyevinn/ad-normalizer/internal/structure"
	"github.com/google/uuid"
)

const fillerId = "NORMALIZER_FILLER"

// MaxEncoreFilenameLength is the maximum length allowed for an Encore output
// filename, i.e. the creative id with EncoreOutputSuffix appended.
const MaxEncoreFilenameLength = 255

// EncoreOutputSuffix is the suffix Encore appends to a job's base name to
// produce the transcoded output filename.
const EncoreOutputSuffix = "_x264_1080_25.mp4"

// CreativeIdTooLong reports whether creativeId would produce an Encore output
// filename longer than MaxEncoreFilenameLength once EncoreOutputSuffix is appended.
func CreativeIdTooLong(creativeId string) bool {
	return len(creativeId)+len(EncoreOutputSuffix) > MaxEncoreFilenameLength
}

// HashCreativeUrl deterministically derives a fixed-length id from a creative
// URL: the same URL always hashes to the same id, but the id's length no
// longer depends on the URL's length.
func HashCreativeUrl(urlStr string) string {
	sum := sha256.Sum256([]byte(urlStr))
	return hex.EncodeToString(sum[:])
}

// linearCreative returns the first creative of ad that has a media file, or nil
// if there is none. That is the case for a wrapper ad, for an ad without
// creatives, and for one with only companion or non-linear creatives.
//
// That a creative has a Linear is not enough: the decoder also gives one to a
// companion or non-linear creative with tracking events.
func linearCreative(ad *vmap.Ad) *vmap.Creative {
	if ad.InLine == nil {
		return nil
	}
	for i := range ad.InLine.Creatives {
		if linear := ad.InLine.Creatives[i].Linear; linear != nil && len(linear.MediaFiles) > 0 {
			return &ad.InLine.Creatives[i]
		}
	}
	return nil
}

// GetBestMediaFileFromVastAd returns the media file with the highest bitrate, or
// an empty one if ad has none with a URL. The bitrate is optional in VAST: a file
// that has none comes after those that do, and the largest picture is used if no
// file has one.
func GetBestMediaFileFromVastAd(ad *vmap.Ad) *vmap.MediaFile {
	bestMediaFile := &vmap.MediaFile{}
	if ad.InLine == nil {
		return bestMediaFile
	}
	for _, c := range ad.InLine.Creatives {
		if c.Linear == nil {
			continue
		}
		for _, m := range c.Linear.MediaFiles {
			if m.Text != "" && (bestMediaFile.Text == "" || betterMediaFile(&m, bestMediaFile)) {
				bestMediaFile = &m
			}
		}
	}
	return bestMediaFile
}

// betterMediaFile reports whether a is to be used rather than b. Between files
// with the same bitrate the first one is kept, as the choice is part of the key.
func betterMediaFile(a, b *vmap.MediaFile) bool {
	if a.Bitrate > 0 || b.Bitrate > 0 {
		return a.Bitrate > b.Bitrate
	}
	return a.Width*a.Height > b.Width*b.Height
}

// GetCreatives returns the creative to serve for each ad, by its key, and the
// number of ads that are left out: those without a media file to transcode or
// without a key.
func GetCreatives(
	vast *vmap.VAST,
	keyField string,
	keyRegex string,
) (creatives map[string]structure.ManifestAsset, leftOut int) {
	creatives = make(map[string]structure.ManifestAsset, len(vast.Ad))
	for _, ad := range vast.Ad {
		mediaFile := GetBestMediaFileFromVastAd(&ad)
		adId, ok := getKey(keyField, keyRegex, &ad, mediaFile)
		if !ok {
			logger.Debug("Skipping ad without a usable linear creative", slog.String("id", ad.Id))
			leftOut++
			continue
		}
		creatives[adId] = structure.ManifestAsset{
			CreativeId:        adId,
			MasterPlaylistUrl: mediaFile.Text,
			Source:            mediaFile.Text,
		}
		logger.Debug("Mapped creative",
			slog.String("adId", adId),
			slog.String("url", mediaFile.Text),
			slog.String("title", ad.InLine.AdTitle))
	}

	return creatives, leftOut
}

func MakeCreatives(creativeUrls []string) map[string]structure.ManifestAsset {
	creatives := make(map[string]structure.ManifestAsset, len(creativeUrls))
	for _, creativeUrl := range creativeUrls {
		adId := UrlToKey(creativeUrl)
		creatives[adId] = structure.ManifestAsset{
			CreativeId:        adId,
			MasterPlaylistUrl: creativeUrl,
			Source:            creativeUrl,
		}
		logger.Debug("Mapped creative",
			slog.String("adId", adId),
			slog.String("url", creativeUrl))
	}
	return creatives
}

func CreateFillerAd(fillerUrl string, sequenceNum int) vmap.Ad {
	return vmap.Ad{
		Id:       fillerId,
		Sequence: sequenceNum,
		InLine: &vmap.InLine{
			Creatives: []vmap.Creative{
				{
					Id: fillerId,
					UniversalAdId: &vmap.UniversalAdId{
						IdRegistry: "eyevinn/ad-normalizer",
						Id:         fillerId,
					},
					Linear: &vmap.Linear{
						MediaFiles: []vmap.MediaFile{
							{
								Bitrate: 1, // Needs to be bigger than zero value for int
								Text:    fillerUrl,
							},
						},
					},
				},
			},
		},
	}
}

// getKey returns the key of the creative to serve for ad. ok is false if ad has
// no media file with a URL, or no universal ad id when that is the key.
func getKey(keyField, keyRegex string, ad *vmap.Ad, mediaFile *vmap.MediaFile) (res string, ok bool) {
	creative := linearCreative(ad)
	if creative == nil || mediaFile.Text == "" {
		return "", false
	}
	switch keyField {
	case "resolution":
		res = strconv.Itoa(mediaFile.Width) + "x" + strconv.Itoa(mediaFile.Height)
	case "url":
		res = HashCreativeUrl(mediaFile.Text)
	default:
		if creative.UniversalAdId == nil {
			return "", false
		}
		re := regexp.MustCompile(keyRegex)
		res = re.ReplaceAllString(creative.UniversalAdId.Id, "")
	}
	return res, true
}

func UrlToKey(urlStr string) string {
	return HashCreativeUrl(urlStr)
}

func ValidPath(path string) bool {
	if path == "" {
		return false
	}
	if path == "/" {
		return false
	}
	if path == "." {
		return false
	}
	return true
}

func ConvertToAssetDescriptionSlice(vast *vmap.VAST) []structure.AssetDescription {
	// the vast is pre-fitlered, should be the same size
	descriptions := make([]structure.AssetDescription, len(vast.Ad))
	for idx, ad := range vast.Ad {
		mediaFile := GetBestMediaFileFromVastAd(&ad)
		descriptions[idx] = convertToAssetDescription(mediaFile, getAdDuration(ad))
	}
	return descriptions
}

func getAdDuration(ad vmap.Ad) vmap.Duration {
	creative := linearCreative(&ad)
	if creative == nil {
		return vmap.Duration{}
	}
	return creative.Linear.Duration
}

func convertToAssetDescription(mediaFile *vmap.MediaFile, duration vmap.Duration) structure.AssetDescription {
	return structure.AssetDescription{
		Uri:      mediaFile.Text,
		Duration: duration.Seconds(),
	}
}

// ReplaceMediaFiles replaces the media files of each ad with its asset. Ads
// without an asset are removed, and so are those that GetCreatives leaves out.
func ReplaceMediaFiles(
	vast *vmap.VAST,
	assets map[string]structure.ManifestAsset,
	keyRegex string,
	keyField string,
	manifestFormat structure.ManifestFormat,
) error {
	newAds := make([]vmap.Ad, 0, len(vast.Ad))
	for _, ad := range vast.Ad {
		mediaFile := GetBestMediaFileFromVastAd(&ad)
		adId, ok := getKey(keyField, keyRegex, &ad, mediaFile)
		if !ok {
			continue
		}
		if asset, found := assets[adId]; found {
			newAd := ad
			newMediaFile := *mediaFile // Copy to overwrite
			newMediaFile.Text = asset.MasterPlaylistUrl
			newMediaFile.MediaType = manifestFormat.MediaType()
			linearCreative(&newAd).Linear.MediaFiles = []vmap.MediaFile{
				newMediaFile,
			}
			newAds = append(newAds, newAd)
		}
	}
	vast.Ad = newAds
	return nil
}

func CreateOutputUrl(bucket url.URL, folder string) string {
	newPath := bucket.JoinPath(folder, uuid.New().String(), "/")
	return newPath.String()
}

// ReplaceSubdomain replaces the subdomain of a URL with a new subdomain.
// if the URL has no subdomain, it adds the new subdomain before the existing host.
func ReplaceSubdomain(start url.URL, subdomain string) url.URL {
	hostParts := strings.Split(start.Host, ".")
	if len(hostParts) > 2 {
		hostParts[0] = subdomain
		start.Host = strings.Join(hostParts, ".")
	} else if len(hostParts) == 2 {
		hostParts = []string{subdomain, hostParts[0], hostParts[1]}
		start.Host = strings.Join(hostParts, ".")
	} else {
		hostParts = []string{subdomain, start.Host}
		start.Host = strings.Join(hostParts, ".")
	}
	return start

}
