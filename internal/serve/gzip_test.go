package serve

import (
	"bytes"
	"compress/gzip"
	"os"
	"testing"

	"github.com/matryer/is"
)

func gzipped(t *testing.T, level int, members ...[]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	for _, member := range members {
		zw, err := gzip.NewWriterLevel(&buf, level)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := zw.Write(member); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return buf.Bytes()
}

func TestDecompressGzip(t *testing.T) {
	vast, err := os.ReadFile("../test_data/testVast.xml")
	if err != nil {
		t.Fatal(err)
	}
	large := bytes.Repeat(vast, 40)
	cases := []struct {
		name string
		body []byte
		want []byte
	}{
		{"fastest", gzipped(t, gzip.BestSpeed, vast), vast},
		{"default level", gzipped(t, gzip.DefaultCompression, vast), vast},
		{"stored", gzipped(t, gzip.NoCompression, vast), vast},
		{"huffman only", gzipped(t, gzip.HuffmanOnly, vast), vast},
		{"larger than the window", gzipped(t, gzip.BestCompression, large), large},
		{"several members", gzipped(t, gzip.BestSpeed, vast, large), append(bytes.Clone(vast), large...)},
		{"empty document", gzipped(t, gzip.BestSpeed, nil), []byte{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			is := is.New(t)
			got, err := decompressGzip(bytes.NewReader(c.body))
			is.NoErr(err)
			is.True(bytes.Equal(got, c.want))
		})
	}
}

func TestDecompressGzipRejectsBrokenBodies(t *testing.T) {
	whole := gzipped(t, gzip.DefaultCompression, bytes.Repeat([]byte("<VAST></VAST>"), 500))
	wrongChecksum := bytes.Clone(whole)
	wrongChecksum[len(wrongChecksum)-8] ^= 0xff
	cases := []struct {
		name string
		body []byte
	}{
		{"not gzip", []byte("<VAST></VAST>")},
		{"empty body", nil},
		{"cut short", whole[:len(whole)/2]},
		{"wrong checksum", wrongChecksum},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			is := is.New(t)
			got, err := decompressGzip(bytes.NewReader(c.body))
			is.True(err != nil)
			is.Equal(len(got), 0)
		})
	}
}
