package util

import (
	"net/url"
	"strings"
	"testing"

	"github.com/Eyevinn/VMAP/vmap"
	"github.com/Eyevinn/ad-normalizer/internal/structure"
	"github.com/matryer/is"
)

func TestCreativeIdTooLong(t *testing.T) {
	is := is.New(t)
	// 255 - len("_x264_1080_25.mp4") == 237, so this is exactly at the limit
	atLimit := strings.Repeat("a", 255-len(EncoreOutputSuffix))
	is.True(!CreativeIdTooLong(atLimit))
	is.True(CreativeIdTooLong(atLimit + "a"))
}

func TestGetBestMediaFileFromVastAd(t *testing.T) {
	is := is.New(t)
	ad := defaultAd()
	res := GetBestMediaFileFromVastAd(&ad)
	is.Equal(res.Bitrate, 2000)
	is.Equal(res.Width, 1280)
	is.Equal(res.Height, 720)
}

func TestGetBestMediaFileWithoutBitrate(t *testing.T) {
	file := func(url string, bitrate, width int) vmap.MediaFile {
		return vmap.MediaFile{Text: url, Bitrate: bitrate, Width: width, Height: width / 2}
	}
	cases := []struct {
		name  string
		files []vmap.MediaFile
		want  string
	}{
		{"no files", nil, ""},
		{"one file", []vmap.MediaFile{file("a", 0, 0)}, "a"},
		{"no bitrates, largest last", []vmap.MediaFile{file("a", 0, 640), file("b", 0, 1920)}, "b"},
		{"no bitrates, largest first", []vmap.MediaFile{file("a", 0, 1920), file("b", 0, 640)}, "a"},
		{"no bitrates or sizes", []vmap.MediaFile{file("a", 0, 0), file("b", 0, 0)}, "a"},
		{"a bitrate wins over a size", []vmap.MediaFile{file("a", 0, 1920), file("b", 1, 640)}, "b"},
		{"a bitrate wins when it is first", []vmap.MediaFile{file("a", 1, 640), file("b", 0, 1920)}, "a"},
		{"same bitrate keeps the first", []vmap.MediaFile{file("a", 5, 640), file("b", 5, 1920)}, "a"},
		{"a file without a url is not used", []vmap.MediaFile{file("", 9, 1920), file("b", 0, 0)}, "b"},
		{"no file with a url", []vmap.MediaFile{file("", 9, 1920)}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			is := is.New(t)
			ad := vmap.Ad{InLine: &vmap.InLine{Creatives: []vmap.Creative{{Linear: &vmap.Linear{MediaFiles: c.files}}}}}
			is.Equal(GetBestMediaFileFromVastAd(&ad).Text, c.want)

			vast := vmap.VAST{Ad: []vmap.Ad{ad}}
			creatives, leftOut := GetCreatives(&vast, "url", "")
			if c.want == "" {
				is.Equal(len(creatives), 0) // no job for an empty url
				is.Equal(leftOut, 1)
				return
			}
			is.Equal(creatives[HashCreativeUrl(c.want)].Source, c.want)
			is.Equal(leftOut, 0)
		})
	}
}

func TestGetCreatives(t *testing.T) {
	vast := DefaultVast()
	is := is.New(t)
	cases := []struct {
		key         string
		regex       string
		expectedKey string
	}{
		{
			key:         "resolution",
			regex:       "",
			expectedKey: "1280x720",
		},
		{
			key:         "url",
			regex:       "[^a-zA-Z0-9]",
			expectedKey: HashCreativeUrl("http://example.com/video2.mp4"),
		},
	}
	for _, c := range cases {
		t.Run(c.key, func(t *testing.T) {
			creatives, leftOut := GetCreatives(vast, c.key, c.regex)
			is.Equal(leftOut, 0)
			is.Equal(len(creatives), 1)
			is.Equal(creatives[c.expectedKey].CreativeId, c.expectedKey)
			is.Equal(creatives[c.expectedKey].MasterPlaylistUrl, "http://example.com/video2.mp4")
		})
	}
}

func TestReplaceSubdomain(t *testing.T) {
	is := is.New(t)
	oldUrl, _ := url.Parse("http://old-subdomain.example.com/video1.mp4")
	newSubdomain := "new-subdomain"
	res := ReplaceSubdomain(*oldUrl, newSubdomain)
	is.Equal(res.Host, "new-subdomain.example.com")

}

func TestSubdomainLocalhost(t *testing.T) {
	is := is.New(t)
	oldUrl, _ := url.Parse("http://localhost:1337/video1.mp4")
	newSubdomain := "new-subdomain"
	res := ReplaceSubdomain(*oldUrl, newSubdomain)
	is.Equal(res.Host, "new-subdomain.localhost:1337")
}

func TestReplaceMediaFiles(t *testing.T) {
	vast := DefaultVast()
	is := is.New(t)
	vast.Ad = append(vast.Ad, vmap.Ad{
		InLine: &vmap.InLine{
			Creatives: []vmap.Creative{
				{
					Linear: &vmap.Linear{
						MediaFiles: []vmap.MediaFile{
							{Bitrate: 1000, Width: 640, Height: 360, Text: "http://example2.com/video1.mp4"},
							{Bitrate: 2000, Width: 1280, Height: 720, Text: "http://example2.com/video2.mp4"},
						},
					},
				},
			},
		},
	})
	assets := make(map[string]structure.ManifestAsset)
	assets["httpexamplecomvideo2mp4"] = structure.ManifestAsset{
		CreativeId:        "httpexamplecomvideo2mp4",
		MasterPlaylistUrl: "http://example.com/video2/index.m3u8",
	}
	err := ReplaceMediaFiles(vast, assets, "[^a-zA-Z0-9]", "url", structure.ManifestFormatHLS)
	is.NoErr(err)
	is.Equal(len(assets), 1)
}

func TestCreateFillerAd(t *testing.T) {
	is := is.New(t)
	returnedAd := CreateFillerAd("http://example.com/video.mp4", 10)
	is.Equal(returnedAd.Id, fillerId)
	is.Equal(returnedAd.Sequence, 10)
	creative := returnedAd.InLine.Creatives[0]
	is.Equal(creative.Linear.MediaFiles[0].Text, "http://example.com/video.mp4")
	is.Equal(creative.Linear.MediaFiles[0].Bitrate, 1)

}

func TestCreateOutputUrl(t *testing.T) {
	is := is.New(t)
	bucketUrl, _ := url.Parse("s3://example.com/transcoding-output/")
	folder := "test-creative-id"
	res := CreateOutputUrl(*bucketUrl, folder)
	is.True(strings.HasPrefix(res, "s3://example.com/transcoding-output/test-creative-id/"))
}

func DefaultVast() *vmap.VAST {
	return &vmap.VAST{
		Version: "4.0",
		Ad: []vmap.Ad{
			defaultAd(),
		},
	}
}

func defaultAd() vmap.Ad {
	return vmap.Ad{
		InLine: &vmap.InLine{
			Creatives: []vmap.Creative{
				{
					Linear: &vmap.Linear{
						MediaFiles: []vmap.MediaFile{
							{Bitrate: 1000, Width: 640, Height: 360, Text: "http://example.com/video1.mp4"},
							{Bitrate: 2000, Width: 1280, Height: 720, Text: "http://example.com/video2.mp4"},
						},
					},
				},
			},
		},
	}
}

// linearCreativeXml is a creative with a universal ad id and a media file.
const linearCreativeXml = `<Creative><UniversalAdId idRegistry="r">UA-1</UniversalAdId><Linear>` +
	`<Duration>00:00:10</Duration><MediaFiles><MediaFile bitrate="5">http://example.com/1.mp4</MediaFile>` +
	`</MediaFiles></Linear></Creative>`

const companionCreativeXml = `<Creative><CompanionAds>` +
	`<Companion width="1" height="1"></Companion></CompanionAds></Creative>`

// The decoder gives a creative with tracking events a Linear, also if they are
// those of a companion or a non-linear ad.
const trackedCompanionXml = `<Creative><CompanionAds><Companion width="1" height="1"><TrackingEvents>` +
	`<Tracking event="creativeView">http://example.com/t</Tracking></TrackingEvents></Companion>` +
	`</CompanionAds></Creative>`

const trackedNonLinearXml = `<Creative><UniversalAdId idRegistry="r">UA-2</UniversalAdId>` +
	`<NonLinearAds><TrackingEvents><Tracking event="start">http://example.com/t</Tracking>` +
	`</TrackingEvents></NonLinearAds></Creative>`

func inLineAd(creatives string) string {
	return `<Ad id="1"><InLine><Creatives>` + creatives + `</Creatives></InLine></Ad>`
}

func TestAdsWithoutLinearCreativeAreLeftOut(t *testing.T) {
	good := inLineAd(linearCreativeXml)
	cases := []struct {
		name, ads string
		served    int
	}{
		{"wrapper", `<Ad id="0"><Wrapper></Wrapper></Ad>` + good, 1},
		{"empty ad", `<Ad id="0"></Ad>` + good, 1},
		{"empty inline", `<Ad id="0"><InLine></InLine></Ad>` + good, 1},
		{"empty creative only", inLineAd(`<Creative></Creative>`) + good, 1},
		{"companion only", inLineAd(companionCreativeXml), 0},
		{"companion before linear", inLineAd(companionCreativeXml + linearCreativeXml), 1},
		{"tracked companion only", inLineAd(trackedCompanionXml), 0},
		{"tracked companion before linear", inLineAd(trackedCompanionXml + linearCreativeXml), 1},
		{"tracked non-linear only", inLineAd(trackedNonLinearXml), 0},
		{"tracked non-linear before linear", inLineAd(trackedNonLinearXml + linearCreativeXml), 1},
		{"companion after linear", inLineAd(linearCreativeXml + companionCreativeXml), 1},
	}
	for _, c := range cases {
		for _, keyField := range []string{"universalAdId", "url", "resolution"} {
			t.Run(c.name+"/"+keyField, func(t *testing.T) {
				is := is.New(t)
				vast, err := vmap.DecodeVastScan([]byte(`<VAST version="4.0">` + c.ads + `</VAST>`))
				is.NoErr(err)

				creatives, leftOut := GetCreatives(&vast, keyField, "[^a-zA-Z0-9]")
				is.Equal(leftOut, len(vast.Ad)-c.served)
				is.Equal(len(creatives), c.served)
				for key, creative := range creatives {
					is.Equal(creative.Source, "http://example.com/1.mp4")
					creative.MasterPlaylistUrl = "http://example.com/1.m3u8"
					creatives[key] = creative
				}

				err = ReplaceMediaFiles(&vast, creatives, "[^a-zA-Z0-9]", keyField, structure.ManifestFormatHLS)
				is.NoErr(err)
				is.Equal(len(vast.Ad), c.served)
				for _, ad := range vast.Ad {
					for _, creative := range ad.InLine.Creatives {
						// Only the linear creative has a media file, and it is the asset.
						isLinear := creative.UniversalAdId != nil && creative.UniversalAdId.Id == "UA-1"
						hasMedia := creative.Linear != nil && len(creative.Linear.MediaFiles) > 0
						is.Equal(hasMedia, isLinear)
						if hasMedia {
							is.Equal(creative.Linear.MediaFiles[0].Text, "http://example.com/1.m3u8")
						}
					}
				}
				for _, asset := range ConvertToAssetDescriptionSlice(&vast) {
					is.Equal(asset.Uri, "http://example.com/1.m3u8")
					is.Equal(asset.Duration, 10.0)
				}
			})
		}
	}
}

func TestAdWithoutUniversalAdIdIsLeftOutWhenItIsTheKey(t *testing.T) {
	is := is.New(t)
	vast := DefaultVast() // has no universal ad id
	creatives, leftOut := GetCreatives(vast, "universalAdId", "[^a-zA-Z0-9]")
	is.Equal(len(creatives), 0)
	is.Equal(leftOut, 1)
	creatives, leftOut = GetCreatives(vast, "url", "")
	is.Equal(len(creatives), 1)
	is.Equal(leftOut, 0)
}
