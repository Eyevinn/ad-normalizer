package config

import (
	"strings"
	"testing"
	"time"

	"github.com/matryer/is"
)

func TestReadConfig(t *testing.T) {
	is := is.New(t)
	configVars := []struct {
		name  string
		value string
	}{
		{"ENCORE_URL", "http://demo-encore.osaas.io"},
		{"REDIS_URL", "redis://demo-valkey.osaas.io"},
		{"REDIS_CLUSTER", "true"},
		{"AD_SERVER_URL", "http://test-ad-server.osaas.io"},
		{"OUTPUT_BUCKET_URL", "s3://test-bucket.osaas.io"},
		{"KEY_FIELD", "url"},
		{"KEY_REGEX", "^[^a-zA-Z0-9]"},
		{"ENCORE_PROFILE", "ad-profile"},
		{"ASSET_SERVER_URL", "http://test-asset-server.osaas.io"},
		{"JIT_PACKAGE", "true"},
		{"ROOT_URL", "http://ad-normalizer.osaas.io"},
		{"PACKAGING_QUEUE", "normalizer-package"},
		{"IN_FLIGHT_TTL", "10"},
		{"PPROF_PORT", "6060"},
		{"ASSET_CHECK_CACHE_TTL", "60"},
		{"CREATIVE_CACHE_TTL", "30"},
	}
	for _, v := range configVars {
		t.Setenv(v.name, v.value)
	}
	config, err := ReadConfig()
	is.NoErr(err)
	is.Equal(config.EncoreUrl.String(), "http://demo-encore.osaas.io")
	is.Equal(config.ValkeyUrl, "redis://demo-valkey.osaas.io")
	is.Equal(config.AdServerUrl.String(), "http://test-ad-server.osaas.io")
	is.Equal(config.BucketUrl.String(), "s3://test-bucket.osaas.io")
	is.Equal(config.InFlightTtl, 10)
	is.Equal(config.KeyField, "url")
	is.Equal(config.KeyRegex, "^[^a-zA-Z0-9]")
	is.Equal(config.EncoreProfile, "ad-profile")
	is.Equal(config.ValkeyCluster, true)
	is.Equal(config.PProfPort, "6060")
	is.Equal(config.AssetCheckCacheTtl, time.Minute)
	is.Equal(config.CreativeCacheTtl, 30*time.Second)
}

func TestPProfPortNotSet(t *testing.T) {
	is := is.New(t)
	configVars := []struct {
		name  string
		value string
	}{
		{"ENCORE_URL", "http://demo-encore.osaas.io"},
		{"REDIS_URL", "redis://demo-valkey.osaas.io"},
		{"AD_SERVER_URL", "http://test-ad-server.osaas.io"},
		{"OUTPUT_BUCKET_URL", "s3://test-bucket.osaas.io"},
		{"ASSET_SERVER_URL", "http://test-asset-server.osaas.io"},
		{"ROOT_URL", "http://ad-normalizer.osaas.io"},
	}
	for _, v := range configVars {
		t.Setenv(v.name, v.value)
	}
	config, err := ReadConfig()
	is.NoErr(err)
	is.Equal(config.PProfPort, "")
}

func TestPProfPortInvalid(t *testing.T) {
	is := is.New(t)
	configVars := []struct {
		name  string
		value string
	}{
		{"ENCORE_URL", "http://demo-encore.osaas.io"},
		{"REDIS_URL", "redis://demo-valkey.osaas.io"},
		{"AD_SERVER_URL", "http://test-ad-server.osaas.io"},
		{"OUTPUT_BUCKET_URL", "s3://test-bucket.osaas.io"},
		{"ASSET_SERVER_URL", "http://test-asset-server.osaas.io"},
		{"ROOT_URL", "http://ad-normalizer.osaas.io"},
		{"PPROF_PORT", "not-a-port"},
	}
	for _, v := range configVars {
		t.Setenv(v.name, v.value)
	}
	config, err := ReadConfig()
	is.NoErr(err)
	is.Equal(config.PProfPort, "6060")
}

func TestPProfPortOutOfRange(t *testing.T) {
	is := is.New(t)
	configVars := []struct {
		name  string
		value string
	}{
		{"ENCORE_URL", "http://demo-encore.osaas.io"},
		{"REDIS_URL", "redis://demo-valkey.osaas.io"},
		{"AD_SERVER_URL", "http://test-ad-server.osaas.io"},
		{"OUTPUT_BUCKET_URL", "s3://test-bucket.osaas.io"},
		{"ASSET_SERVER_URL", "http://test-asset-server.osaas.io"},
		{"ROOT_URL", "http://ad-normalizer.osaas.io"},
		{"PPROF_PORT", "99999"},
	}
	for _, v := range configVars {
		t.Setenv(v.name, v.value)
	}
	config, err := ReadConfig()
	is.NoErr(err)
	is.Equal(config.PProfPort, "6060")
}

func TestCacheTtls(t *testing.T) {
	names := []string{"ASSET_CHECK_CACHE_TTL", "CREATIVE_CACHE_TTL"}
	cases := []struct {
		name  string
		value string // not set if "unset"
		want  time.Duration
		valid bool
	}{
		{"off by default", "unset", 0, true},
		{"zero turns it off", "0", 0, true},
		{"seconds", "90", 90 * time.Second, true},
		{"negative", "-1", 0, false},
		{"not a number", "1m", 0, false},
		{"empty", "", 0, false},
		{"not decimal", "0x10", 0, false},
		{"too large", "99999999999", 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			is := is.New(t)
			t.Setenv("ENCORE_URL", "http://demo-encore.osaas.io")
			t.Setenv("REDIS_URL", "redis://demo-valkey.osaas.io")
			t.Setenv("AD_SERVER_URL", "http://test-ad-server.osaas.io")
			t.Setenv("OUTPUT_BUCKET_URL", "s3://test-bucket.osaas.io")
			t.Setenv("ASSET_SERVER_URL", "http://test-asset-server.osaas.io")
			t.Setenv("ROOT_URL", "http://ad-normalizer.osaas.io")
			if c.value != "unset" {
				for _, name := range names {
					t.Setenv(name, c.value)
				}
			}
			config, err := ReadConfig()
			is.Equal(config.AssetCheckCacheTtl, c.want)
			is.Equal(config.CreativeCacheTtl, c.want)
			if c.valid {
				is.NoErr(err)
				return
			}
			for _, name := range names {
				is.True(err != nil && strings.Contains(err.Error(), "invalid "+name+" format"))
			}
		})
	}
}

func TestTraceQueryStrings(t *testing.T) {
	cases := []struct {
		name  string
		value string // not set if "unset"
		want  bool
		valid bool
	}{
		{"on by default", "unset", true, true},
		{"on", "true", true, true},
		{"off", "false", false, true},
		{"off in capitals", "FALSE", false, true},
		{"not a boolean", "off", false, false},
		{"empty", "", false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			is := is.New(t)
			t.Setenv("ENCORE_URL", "http://demo-encore.osaas.io")
			t.Setenv("REDIS_URL", "redis://demo-valkey.osaas.io")
			t.Setenv("AD_SERVER_URL", "http://test-ad-server.osaas.io")
			t.Setenv("OUTPUT_BUCKET_URL", "s3://test-bucket.osaas.io")
			t.Setenv("ASSET_SERVER_URL", "http://test-asset-server.osaas.io")
			t.Setenv("ROOT_URL", "http://ad-normalizer.osaas.io")
			if c.value != "unset" {
				t.Setenv("TRACE_QUERY_STRINGS", c.value)
			}
			config, err := ReadConfig()
			is.Equal(config.TraceQueryStrings, c.want)
			if c.valid {
				is.NoErr(err)
				return
			}
			is.True(err != nil && strings.Contains(err.Error(), "invalid TRACE_QUERY_STRINGS format"))
		})
	}
}
