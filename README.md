# civil-os

civil-os is an open-source platform for parcel and property data. It stores
parcels, their geometry, attributes, improvements, zoning, real property
transfers and valuations
in a bitemporal PostGIS database. It serves them through an authenticated API
and vector map tiles.

One deployment serves one jurisdiction. Every service is a container, and the
whole stack runs locally with Docker Compose on synthetic data.

- **[Architecture](docs/architecture.md):** services, APIs, data model,
  configuration and releases.
- **[Public API](api/proto/public/README.md):** the services and how to call
  them, plus the TypeScript SDK
  [`@civil-labs/civil-os-api`](sdk/js/README.md).

## Quickstart

You need [Docker](https://docs.docker.com/get-docker/) with Compose v2.
The stack also runs under podman on SELinux hosts such as Fedora: the bind
mounts carry `z` for that, so the checkout must be on a filesystem with
SELinux labels (not NFS).

```sh
git clone https://github.com/civil-labs/civil-os.git
cd civil-os
docker compose up --build --wait
```

This starts the following, all on fictional data in open ocean:

- PostGIS, with every migration applied and a synthetic dataset of 20 parcels;
- a local [Dex](https://dexidp.io) OIDC server;
- [SeaweedFS](https://github.com/seaweedfs/seaweedfs), an S3-compatible
  object store, at <http://s3.localhost:8333>, holding the instance metadata
  and modeling datasets in a `civil-os-dev` bucket;
- the gateway on <http://localhost:8080>, with the reader, writer and tile
  server behind it.

Containers reach SeaweedFS by the same name. If your host's resolver doesn't
answer `*.localhost` names (some Linux and WSL setups don't), add this line
to your hosts file:

```text
127.0.0.1 s3.localhost
```

`docker compose down -v` stops everything and deletes the database.

With [mise](https://mise.jdx.dev) installed (see [Development](#development)),
`mise run up` and `mise run down` do the same, and `mise run test:e2e` starts
the stack and runs the smoke tests in one go. `mise run up` also prints the
OAuth2 client settings and test login, for API clients such as Bruno or
Postman.

### Try the API with curl

Get an access token for civil-os for the local test user. These are throwaway
credentials from `dev/dex.yaml`. The last scope asks Dex for a token whose
audience is civil-os, which the gateway requires (see [Tokens](#tokens)). With
mise, `TOKEN=$(mise run token)` does the same:

```sh
TOKEN=$(curl -s http://localhost:5556/dex/token \
  -d grant_type=password \
  --data-urlencode 'scope=openid email profile groups audience:server:client_id:civil-os' \
  -d username=dev@example.com -d password=civil-os-dev-password \
  -d client_id=civil-os-dev -d client_secret=civil-os-dev-secret \
  | sed -E 's/.*"access_token":"([^"]+)".*/\1/')
```

Read a parcel. The API speaks [Connect](https://connectrpc.com), so a JSON
`POST` to `/<package>.<Service>/<Method>` works:

```sh
curl -s http://localhost:8080/civil.public.parcels.v1.ParcelsService/GetParcelsWithImprovementSummaryByParcelId \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"parcelIds": ["a0000000-0000-4000-8000-000000000002"]}'
```

Correct its frontage, then read it back. `CorrectParcel` returns the parcel
as of the row it corrected, with a new `etag`; send the `etag` you read to
make the write fail if the row changed since:

```sh
curl -s http://localhost:8080/civil.public.parcels.v1.ParcelsService/CorrectParcel \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"parcelId": "a0000000-0000-4000-8000-000000000002", "fields": {"frontageFt": 72.5}, "updateMask": "frontage_ft"}'

curl -s http://localhost:8080/civil.public.parcels.v1.ParcelsService/GetFrontageFtByParcelId \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"parcelIds": ["a0000000-0000-4000-8000-000000000002"]}'
```

Fetch a vector tile that covers the synthetic parcels:

```sh
curl -s -o tile.mvt -w '%{http_code} %{content_type} %{size_download} bytes\n' \
  -H "Authorization: Bearer $TOKEN" \
  http://localhost:8080/tiles/get_parcel_tiles/14/1820/10181
```

Instance metadata needs no token:

```sh
curl -s http://localhost:8080/civil.public.instance.v1.InstanceService/GetInstanceMetadata \
  -H 'Content-Type: application/json' -d '{}'
```

### Tokens

The gateway authenticates every API call and tile request with an OAuth 2.0
access token, sent as `Authorization: Bearer <token>`. It accepts a token only
if:

- its signature, issuer and expiry are valid (RS256, from
  `CIVIL_OS_GATEWAY_AUTH_SERVER`);
- its `aud` contains civil-os's audience, `CIVIL_OS_GATEWAY_AUDIENCE`;
- when `CIVIL_OS_GATEWAY_ALLOWED_CLIENT_IDS` is set, its `azp` (or `client_id`)
  is one of those apps;
- when `CIVIL_OS_GATEWAY_REQUIRE_JWT_ACCESS_TOKEN=true`, its header has
  `typ: at+jwt` (RFC 9068);
- it has a `sub`, and no `act` claim (delegated tokens aren't supported yet).

**With Dex**, civil-os's audience is a static client that trusts each app
that calls civil-os, and each app asks for it with a scope:

```yaml
staticClients:
  - id: civil-os            # CIVIL_OS_GATEWAY_AUDIENCE
    name: civil-os API
    secret: <any; nobody signs in to it>
    trustedPeers: [my-app]  # every app that calls civil-os
```

The app requests `scope=openid email profile groups audience:server:client_id:civil-os`
and sends the `access_token`. Dex then puts both `civil-os` and the app in
`aud`, and the app in `azp`.

Dex doesn't set `typ: at+jwt`, and its access tokens carry the same claims as
its ID tokens, so leave `CIVIL_OS_GATEWAY_REQUIRE_JWT_ACCESS_TOKEN` off. An ID
token requested with civil-os's audience is then accepted too. An issuer that
issues RFC 9068 access tokens can turn the setting on, and ID tokens then get
401. If an issuer sends neither `azp` nor `client_id`, leave
`CIVIL_OS_GATEWAY_ALLOWED_CLIENT_IDS` unset.

## Development

Tool versions (Go, buf, Node) are pinned in `mise.toml`. Install
[mise](https://mise.jdx.dev), then:

```sh
mise trust && mise install
mise run generate          # regenerate code from api/proto
mise run check             # build, vet, buf lint, unit and handler tests
mise run test:integration  # reader, writer and migration tests (needs Docker)
mise run up                # build and start the local stack, wait until healthy
mise run test:e2e          # (re)start the stack, then run the smoke tests against it
TOKEN=$(mise run token)    # access token for the local test user
mise run down              # stop the stack and delete its database
```

Generated Go code under `api/gen/` and `internal/gen/` is committed. Edit the
protos and run `mise run generate`; don't edit generated files.

Commit messages and PR titles follow
[Conventional Commits](https://www.conventionalcommits.org). Releases come from
them.

## Releases

[release-please](https://github.com/googleapis/release-please) cuts two
independent release streams from `main`:

| Stream | Tag | Publishes |
|---|---|---|
| App | `vX.Y.Z` | `ghcr.io/civil-labs/civil-os/{gateway,database-reader,database-writer,job-runner,tile-server}:vX.Y.Z`, plus a database-migrations ConfigMap on the GitHub Release |
| Public API | `public-api-vX.Y.Z` | `@civil-labs/civil-os-api` on npm, plus `openapi.yaml` on the GitHub Release |

Every merge to `main` builds and publishes `:sha-<short>` images. A release
doesn't rebuild them: `:vX.Y.Z` is the `main` image of the tagged commit, with
the same digest. There is no `latest` tag.

## License

[MIT](LICENSE)
