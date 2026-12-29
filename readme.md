# Ad Normalizer

A Proxy put in front of an ad server that dispatches transcoding and packaging of VAST and VMAP creatives.

---
<div align="center">

## Quick Demo: Open Source Cloud

Run this service in the cloud with a single click.

[![Badge OSC](https://img.shields.io/badge/Try%20it%20out!-1E3A8A?style=for-the-badge&logo=data:image/svg+xml;base64,PHN2ZyB3aWR0aD0iMjQiIGhlaWdodD0iMjQiIHZpZXdCb3g9IjAgMCAyNCAyNCIgZmlsbD0ibm9uZSIgeG1sbnM9Imh0dHA6Ly93d3cudzMub3JnLzIwMDAvc3ZnIj4KPGNpcmNsZSBjeD0iMTIiIGN5PSIxMiIgcj0iMTIiIGZpbGw9InVybCgjcGFpbnQwX2xpbmVhcl8yODIxXzMxNjcyKSIvPgo8Y2lyY2xlIGN4PSIxMiIgY3k9IjEyIiByPSI3IiBzdHJva2U9ImJsYWNrIiBzdHJva2Utd2lkdGg9IjIiLz4KPGRlZnM+CjxsaW5lYXJHcmFkaWVudCBpZD0icGFpbnQwX2xpbmVhcl8yODIxXzMxNjcyIiB4MT0iMTIiIHkxPSIwIiB4Mj0iMTIiIHkyPSIyNCIgZ3JhZGllbnRVbml0cz0idXNlclNwYWNlT25Vc2UiPgo8c3RvcCBzdG9wLWNvbG9yPSIjQzE4M0ZGIi8+CjxzdG9wIG9mZnNldD0iMSIgc3RvcC1jb2xvcj0iIzREQzlGRiIvPgo8L2xpbmVhckdyYWRpZW50Pgo8L2RlZnM+Cjwvc3ZnPgo=)](https://www.liivo.ai/service/eyevinn-ad-normalizer.html)

</div>

---

## Quick Start with Open Source Cloud

> **The fastest way to get started** — Launch a fully configured Ad Normalizer with all dependencies in [Eyevinn Open Source Cloud (OSaaS)](https://www.liivo.ai/service/eyevinn-ad-normalizer.html).

With Open Source Cloud you get:
- Pre-configured Redis, SVT Encore, Encore Packager, and S3 storage
- No infrastructure setup required
- Ready to use in minutes

### Deploy the Complete Ad Pipeline

1. **OSC Web Console** — The easiest way. Go to the [Solutions](https://app.osaas.io/solutions) section in the OSC console and deploy the complete ad pipeline with a few clicks.

2. **Terraform** — For infrastructure-as-code workflows, use our [Terraform example](https://github.com/EyevinnOSC/terraform-examples/tree/main/examples/ad-pipeline) to deploy the complete ad pipeline with a single command.

![Ad Pipeline Architecture](https://raw.githubusercontent.com/EyevinnOSC/terraform-examples/main/examples/ad-pipeline/Ad-pipeline_diagram.png)

---

## How It Works

The ad normalizer uses Redis to keep track of transcoded creatives, and returns the master playlist URLs for the ad assets specified in the VAST or VMAP response from the underlying ad server if they exist. If the service does not know of any packaged assets for a creative, it creates a transcoding job in SVT Encore using the URL provided in the app configuration and listens to Encore callbacks to handle job updates.

On receiving a successful job callback, the normalizer creates a packaging job for the transcoded assets using [encore-packager](https://github.com/Eyevinn/encore-packager). The packager sends a callback on job completion or failure. If the packaging job is successful, the URL of the resulting multivariant playlist is added to the Redis cache.

## API

The service provides two main endpoints:

### VAST Endpoint

The service accepts requests to the endpoint `api/v1/vast`; if the request specifies the content type as `application/xml` or leaves it blank,
it will return a modified VAST file where the mediafile objects have their links replaced with playlist URLs.
HLS manifests are returned by default. DASH manifests can be requested with the `Prefer` header:

```
% curl -v  "http://localhost:8000/api/v1/vast?dur=30"
```

or

```
% curl -v -H 'accept: application/xml' "http://localhost:8000/api/v1/vast?dur=30"
```

will return the same XML result.

```
% curl -v -H 'accept: application/xml' -H 'prefer: manifest-format=dash' "http://localhost:8000/api/v1/vast?dur=30"
```

will return XML with DASH manifest URLs. To explicitly request the default HLS format, use `prefer: manifest-format=vnd.apple.mpegurl`.

if `application/json` content-type is explicitly requested, the normalizer returns JSON conforming to the asset list standard used for HLS interstitials:

```
% curl -v -H 'accept: application/json' "http://localhost:8000/api/v1/vast?dur=30"
```

results in:

```json
{
  "ASSETS": [
    {
      "DURATION": "30",
      "URI": "https://your-minio-endpoint/creativeId/substring/index.m3u8"
    }
  ]
}
```

### VMAP Endpoint

The service also accepts requests to the endpoint `api/v1/vmap`, which handles VMAP (Video Multiple Ad Playlist) documents. The endpoint returns XML with transcoded assets:

```
% curl -v "http://localhost:8000/api/v1/vmap"
```

or

```
% curl -v -H 'accept: application/xml' "http://localhost:8000/api/v1/vmap"
```

will return a modified VMAP

The VMAP endpoint processes all VAST ads within the VMAP document, ensuring that all video assets are properly transcoded and available in the requested manifest format. HLS is returned by default, and DASH can be requested with `prefer: manifest-format=dash`.

Note that the VMAP endpoint does **not** support json as a response type.


### Blacklist endpoint
The service supports blacklisting of source files via the endpoint `api/v1/blacklist`. It accepts POST and DELETE requests.
Both requests expect a body with the following format 
```json
{
  "mediaUrl": "${your media URL}"
}
```
A POST request will add the URL to the blacklist, and a DELETE will remove it.
Whenever a VAST or VMAP response is provided by the ad server, the normalizer will filter out ads with a media file present in the blacklist. 

The most probable use case for this feature is making sure that broken ad assets are not contiuosly added to the encore cue and failing transcodes.

## Requirements

### Option 1: Open Source Cloud (Recommended)

Use [Eyevinn Open Source Cloud](https://www.liivo.ai/service/eyevinn-ad-normalizer.html) to get a fully managed environment with all dependencies pre-configured. This is the recommended approach for most users.

### Option 2: Self-Hosted

To run the ad normalizer on your own infrastructure, you need:

- A Redis instance
- A media processing pipeline:
  - [SVT Encore](https://github.com/svt/encore) — transcoding
  - [Encore Packager](https://github.com/Eyevinn/encore-packager) — HLS packaging
  - S3-compatible storage (e.g., MinIO) — storing transcoded and packaged assets

> **Tip:** You can also create just the media processing pipeline using [Open Source Cloud](https://docs.osaas.io/osaas.wiki/Solution%3A-VOD-Transcoding.html) while running the normalizer yourself.

**Note:** The ad normalizer assumes that your packager is set up with the output subfolder template `$EXTERNALID$/$JOBID$`

## Usage (Self-Hosted)

> **Using Open Source Cloud?** Environment variables are configured through the web interface — [get started here](https://www.liivo.ai/service/eyevinn-ad-normalizer.html).

### Environment variables

| Variable            | Description                                                                                                                                           | Default value  | Mandatory |
| ------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------- | -------------- | --------- |
| `ENCORE_URL`        | The URL of your encore instance                                                                                                                       | none           | yes       |
| `LOG_LEVEL`         | The log level of the service                                                                                                                          | Info           | no        |
| `REDIS_URL`         | The url of your redis instance                                                                                                                        | none           | yes       |
| `AD_SERVER_URL`     | The url of your ad server                                                                                                                             | none           | yes       |
| `PORT`              | The port that the server listens on                                                                                                                   | 8000           | no        |
| `OUTPUT_BUCKET_URL` | The url to the output folder for the packaged assets                                                                                                  | none           | yes       |
| `OSC_ACCESS_TOKEN`  | your OSC access token. Only needed when running encore in Eyevinn OSC                                                                                 | none           | no        |
| `KEY_FIELD`         | The VAST field used as key in the cache. possible non-default values are `resolution` and `url`. If no value is provided, it used the universal Ad Id | universalAdId  | no        |
| `KEY_REGEX`         | RegExp string used to strip away unwanted characters from the key string. Not used when `KEY_FIELD` is `url`, since the URL is hashed into a fixed-length key instead | `[^a-zA-Z0-9]` | no        |
| `ENCORE_PROFILE`    | The transcoding profile used by encore when processing the ads                                                                                        | program        | no        |
| `ASSET_SERVER_URL`  | Base URL used in the links created for manifests. Typical use case is a CDN URL. If not set, a https version of output bucket URL is used             | none           | no        |
| `REDIS_CLUSTER`     | Flag to signal that redis is in cluster mode. Only needed when actually running redis in cluster mode                                                 | false          | no        |
| `JIT_PACKAGE`       | Signals whether packaging of ads is performed JIT. If set, the normalizer does not create packaging jobs                                              | false          | no        |
| `PACKAGING_QUEUE`   | The name of the redis queue used for packaging jobs                                                                                                   | package        | no        |
| `ROOT_URL`          | The root url of the service in your environment, f.ex. `normalizer.domain.com`. used when creating callback URLs for transcoding and packaging jobs   | none           | yes       |
| `IN_FLIGHT_TTL`     | The amount of time (in seconds) that a job can go without updates while still being considered in progress                                            | 3600           | no        |
| `ASSET_CHECK_CACHE_TTL` | How long (in seconds) to remember that a transcoded asset exists. `0` checks every asset on every request. See [Caching lookups](#caching-lookups)    | 0              | no        |
| `CREATIVE_CACHE_TTL` | How long (in seconds) to keep transcoded creatives and blacklist lookups in memory. `0` asks redis on every request. See [Caching lookups](#caching-lookups) | 0              | no        |
| `VERSION`           | The service version. Used for metrics and telemetry                                                                                                   | none           | no        |
| `ENVIRONMENT`       | The environment the service is running in. Used for telemetry and metrics                                                                             | none           | no        |
| `TRACE_QUERY_STRINGS` | Whether traces include the query string of each request (`url.query`). Set to `false` if your requests carry personal data, such as consent strings or advertising IDs | true           | no        |

### Caching lookups

For every ad in a response, the normalizer looks up the creative and the blacklist in redis. If the creative has been transcoded, it also requests the asset to check that it still exists. The results can be kept in the memory of each instance, which shortens the response time and lowers the load on redis and the asset server. Both caches are off by default.

- `ASSET_CHECK_CACHE_TTL`: an asset that was removed from the asset server can still be served for this long. Only a `200` response is remembered. While this cache is on, a check that takes more than 10 seconds counts as failed. As without the cache, an ad whose check fails is served, so an asset server that takes longer than that to answer `404` keeps a removed ad in the responses.
- `CREATIVE_CACHE_TTL`: a change in redis made by another instance, such as a new blacklist entry, can take this long to have effect. Changes made by the instance itself have effect at once. Only creatives with a finished transcoding are kept, so new ads are served as soon as they are ready.

Each instance keeps up to 10 000 creatives, 10 000 blacklist lookups and 10 000 asset checks. Lookups that do not fit are made on every request, as without the cache.

### Starting the service

```bash
go run ./...
```


## Development

When developing, it is recommended that you put the required variables in a dotenv file at the repository root. This will make it easier to iterate and change environment variables throughout the development process.
Before pushing changes to the repo, please run the following steps to make sure your pipeline will succeed:

- `make test` to verify that your changes do not break existing functionality (if adding features, it is good practice to also write tests).
- If you are adding new features, it is also recommended to run `make coverage` in order to make sure that the new functionality has adequate test coverage.
- `make lint` will run `golangci-lint` to ensure that the code still follows the formatting standards. Errors should be fixed, as the pipeline won't succeed otherwise. Warnings should be handled on a case-by-case basis.
- `make format` will run `gofmt` on the entire codebase.

### Contributing

See [CONTRIBUTING](CONTRIBUTING.md)

# Support

Join our [community on Slack](http://slack.streamingtech.se) where you can post any questions regarding any of our open source projects. Eyevinn's consulting business can also offer you:

- Further development of this component
- Customization and integration of this component into your platform
- Support and maintenance agreement

Contact [sales@eyevinn.se](mailto:sales@eyevinn.se) if you are interested.

# About Eyevinn Technology

[Eyevinn Technology](https://www.eyevinntechnology.se) is an independent consultant firm specialized in video and streaming. Independent in a way that we are not commercially tied to any platform or technology vendor. As our way to innovate and push the industry forward we develop proof-of-concepts and tools. The things we learn and the code we write we share with the industry in [blogs](https://dev.to/video) and by open sourcing the code we have written.

Want to know more about Eyevinn and how it is to work here. Contact us at work@eyevinn.se!
