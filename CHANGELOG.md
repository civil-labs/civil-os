# Changelog

## [0.12.0](https://github.com/civil-labs/civil-os/compare/v0.11.1...v0.12.0) (2027-01-02)


### ⚠ BREAKING CHANGES

* (1) GET /health is removed from the gateway and job-runner. Every Go service now answers GET /readyz, for deciding whether to send it traffic, and GET /livez, for deciding whether to restart it. (2) grpc.health.v1.Health on the database reader, database writer and job-runner now reports NOT_SERVING whenever the database is down, so don't restart a service on it: use GET /livez. (3) The database-reader, database-writer and job-runner images no longer contain grpc_health_probe.

### Features

* modeling run checks ([#264](https://github.com/civil-labs/civil-os/issues/264)) ([34b4483](https://github.com/civil-labs/civil-os/commit/34b44831369fab20af9f748d3b95aebe821110f1))
* modeling run tables ([#260](https://github.com/civil-labs/civil-os/issues/260)) ([da8760c](https://github.com/civil-labs/civil-os/commit/da8760c3fe0b9f09f21a90d5eca9d60aae06bf56))
* modeling runs API ([#265](https://github.com/civil-labs/civil-os/issues/265)) ([e781ca9](https://github.com/civil-labs/civil-os/commit/e781ca9a7209ae9bd7764c8d614cf66c2f179665))
* serve /readyz and /livez on every Go service ([08e0022](https://github.com/civil-labs/civil-os/commit/08e00229cabc1963ba376f093b966db1e914c471))

## [0.11.1](https://github.com/civil-labs/civil-os/compare/v0.11.0...v0.11.1) (2026-12-29)


### Bug Fixes

* return a named valuation's own values ([#247](https://github.com/civil-labs/civil-os/issues/247)) ([952363f](https://github.com/civil-labs/civil-os/commit/952363fc42f4b81e73487ba0b22f693d4fa75ec9))

## [0.11.0](https://github.com/civil-labs/civil-os/compare/v0.10.0...v0.11.0) (2026-12-28)


### ⚠ BREAKING CHANGES

* NeighborhoodDefinition.is_legal and Neighborhood.neighborhood_definition_ids are removed, and their field numbers reused by etag and a single neighborhood_definition_id. The migration drops every neighborhood assignment and its history, and fails on a database that still has neighborhoods: run the pre-migration script in the release notes first, then reload. Readers and writers from earlier releases can't run against the migrated schema.

### Features

* add affordance type write APIs ([#193](https://github.com/civil-labs/civil-os/issues/193)) ([ca75946](https://github.com/civil-labs/civil-os/commit/ca7594679a72e1bca39d87846e551ca08cf4ac6d))
* add improvement type write APIs ([#177](https://github.com/civil-labs/civil-os/issues/177)) ([50bf50f](https://github.com/civil-labs/civil-os/commit/50bf50f4e5f749236818bdf5b91df40aa16f6281))
* add land use write APIs ([#171](https://github.com/civil-labs/civil-os/issues/171)) ([400db71](https://github.com/civil-labs/civil-os/commit/400db718b3c98641b76d21fb56147cf5a35b331b))
* add the public storage messages ([#212](https://github.com/civil-labs/civil-os/issues/212)) ([e606c05](https://github.com/civil-labs/civil-os/commit/e606c0567448512ce08fc4181b942c89ea2a1ed5))
* create, correct and change parties ([#204](https://github.com/civil-labs/civil-os/issues/204)) ([40a7d50](https://github.com/civil-labs/civil-os/commit/40a7d508f959b88e3111d729c2ea707d382d006c))
* create, correct and delete neighborhoods and definitions ([#220](https://github.com/civil-labs/civil-os/issues/220)) ([dc10161](https://github.com/civil-labs/civil-os/commit/dc101612dd7cc555f5333f83aebf386917281160))
* create, correct, change and delete parcel neighborhoods ([#221](https://github.com/civil-labs/civil-os/issues/221)) ([5f328e0](https://github.com/civil-labs/civil-os/commit/5f328e007216504225384aeedde1e78c0959631e))
* job-runner service with operation retention ([#228](https://github.com/civil-labs/civil-os/issues/228)) ([a019af6](https://github.com/civil-labs/civil-os/commit/a019af68f36990d518e275d34e0f3ccae874b375))
* jobs schema and operations table ([#227](https://github.com/civil-labs/civil-os/issues/227)) ([39998fd](https://github.com/civil-labs/civil-os/commit/39998fd47d4ad9c87958813701c52960f44106f1))
* legal-only neighborhoods, each in one definition ([dd5a7e7](https://github.com/civil-labs/civil-os/commit/dd5a7e714c3f23b3afd57f5ee193704eb6f5f258))
* modeling dataset exporter ([#242](https://github.com/civil-labs/civil-os/issues/242)) ([6b0561b](https://github.com/civil-labs/civil-os/commit/6b0561b5080a67e93f4440daf666be425b47be80))
* modeling dataset tables ([#241](https://github.com/civil-labs/civil-os/issues/241)) ([1e1014c](https://github.com/civil-labs/civil-os/commit/1e1014cd23662395e5d797d69ac3d1f1369753ee))
* modeling datasets API ([#243](https://github.com/civil-labs/civil-os/issues/243)) ([8d379a5](https://github.com/civil-labs/civil-os/commit/8d379a5136a388863f4afb1afa840a35dce4b424))
* operations API ([#230](https://github.com/civil-labs/civil-os/issues/230)) ([d316e04](https://github.com/civil-labs/civil-os/commit/d316e0411917fd3418235e73e8cc3f1b6fe64839))
* party bounds and etags, and parties without a mailing address ([#202](https://github.com/civil-labs/civil-os/issues/202)) ([2dee9cf](https://github.com/civil-labs/civil-os/commit/2dee9cf535db3e619ecd8152c7ae9ec5de03a2cd))
* retire and void parties, and correct their boundaries ([#205](https://github.com/civil-labs/civil-os/issues/205)) ([b5f696b](https://github.com/civil-labs/civil-os/commit/b5f696b34e3031e5440c8550bddb8fb572a91ed2))
* retire parcel neighborhoods and correct their boundaries ([#222](https://github.com/civil-labs/civil-os/issues/222)) ([0839350](https://github.com/civil-labs/civil-os/commit/0839350c1e79747cb1e3a3fbf866fb6eeda20fe2))


### Bug Fixes

* record improvement attribute history ([#183](https://github.com/civil-labs/civil-os/issues/183)) ([8496665](https://github.com/civil-labs/civil-os/commit/8496665b6c716d773d8b28111b67e7d206843b13))
* stop callers redirecting the history trigger functions ([#181](https://github.com/civil-labs/civil-os/issues/181)) ([3fe4c6c](https://github.com/civil-labs/civil-os/commit/3fe4c6c4e38c5c08217a4dc937178948a4c05842))

## [0.10.0](https://github.com/civil-labs/civil-os/compare/v0.9.0...v0.10.0) (2026-12-08)


### ⚠ BREAKING CHANGES

* UpdateParcel is removed; use CorrectParcel.

### Features

* add administrative area write APIs ([#151](https://github.com/civil-labs/civil-os/issues/151)) ([a50c1ae](https://github.com/civil-labs/civil-os/commit/a50c1ae21fc8266081f2ac90c9d71f830ddf68cc))
* add country write APIs ([#147](https://github.com/civil-labs/civil-os/issues/147)) ([7369dd4](https://github.com/civil-labs/civil-os/commit/7369dd4321f24b69762d0e6f8e31ce23c603efd5))
* change, retire and void parcels ([#157](https://github.com/civil-labs/civil-os/issues/157)) ([25dd7f3](https://github.com/civil-labs/civil-os/commit/25dd7f34a0c9268bb43768cae1efb8dc377ca66e))
* country etags and GetCountryNames ([#145](https://github.com/civil-labs/civil-os/issues/145)) ([f99ed22](https://github.com/civil-labs/civil-os/commit/f99ed22636d2339cfd83e8ef29427b42a9cead6f))
* create and correct parcels, replacing UpdateParcel ([35d0fdf](https://github.com/civil-labs/civil-os/commit/35d0fdf11e652a3fc804915aeb928082603960a3))
* land use etags and name normalization functions ([#169](https://github.com/civil-labs/civil-os/issues/169)) ([1b69507](https://github.com/civil-labs/civil-os/commit/1b69507d0bbe4c8c035e3c3afcc97ab85e3c87b2))
* move and remove parcel boundaries ([#160](https://github.com/civil-labs/civil-os/issues/160)) ([70721d6](https://github.com/civil-labs/civil-os/commit/70721d6e4ca821631cac314bf6a80d830e155ccd))
* parcel bounds, etags and geometry reads ([#155](https://github.com/civil-labs/civil-os/issues/155)) ([b6f6f7a](https://github.com/civil-labs/civil-os/commit/b6f6f7a3c0a551f557700fb2cd27d9cddefd79ef))

## [0.9.0](https://github.com/civil-labs/civil-os/compare/v0.8.0...v0.9.0) (2026-12-02)


### ⚠ BREAKING CHANGES

* the gateway needs CIVIL_OS_GATEWAY_AUDIENCE and accepts only tokens whose aud contains it. CIVIL_OS_GATEWAY_ALLOWED_CLIENT_IDS is now optional and checks azp (or client_id), not aud. Upgrade in this order: register civil-os's audience at the issuer (with Dex, a civil-os client whose trustedPeers lists each app); have each app request it (with Dex, scope audience:server:client_id:civil-os) and send the access token; then upgrade civil-os with CIVIL_OS_GATEWAY_AUDIENCE set.
* The database now requires every administrative area to have a country, and an address's area to belong to the address's country. Before a database takes this release, its loaders must set country_id on every administrative area and fix any address row that breaks the rule. The queries in docs/archive/address-area-country-constraint/spec.md ("Before a deployment migrates") list every such row. A database with any left fails to migrate and is unchanged. The migration reads all of core.address_attributes while holding a lock, so address reads and writes wait for it: migrate at a quiet time.

### Features

* authenticate API calls with access tokens ([#138](https://github.com/civil-labs/civil-os/issues/138)) ([d0277d5](https://github.com/civil-labs/civil-os/commit/d0277d59640ab5b29e7a5bf9856192754dcdb014))
* enforce in the database that an address's area belongs to its country ([352394e](https://github.com/civil-labs/civil-os/commit/352394e7c270c0667b24533e73a0b4ea94abd292))

## [0.8.0](https://github.com/civil-labs/civil-os/compare/v0.7.2...v0.8.0) (2026-12-01)


### ⚠ BREAKING CHANGES

* DexService (civil.public.dex.v1) is removed from the public API. Deployments can drop CIVIL_OS_GATEWAY_DEX_GRPC_ADDRESS; the gateway ignores it.

### Features

* authorize gateway requests with an OPA policy ([#128](https://github.com/civil-labs/civil-os/issues/128)) ([3fc26f3](https://github.com/civil-labs/civil-os/commit/3fc26f313635cecd5047e5d344551718c5d7d4fe))
* log one line per gateway request ([#127](https://github.com/civil-labs/civil-os/issues/127)) ([3b587d4](https://github.com/civil-labs/civil-os/commit/3b587d419fa73f3c0eb09eb37297089f3eef29c8))
* remove DexService from the public API ([#126](https://github.com/civil-labs/civil-os/issues/126)) ([251cf5a](https://github.com/civil-labs/civil-os/commit/251cf5af3f96cd37eef6488d894d037d49fde28b))


### Bug Fixes

* never log the caller's bearer token in the gateway ([#117](https://github.com/civil-labs/civil-os/issues/117)) ([14f51a8](https://github.com/civil-labs/civil-os/commit/14f51a82211276b2e9641d4c9a55ffe853119d7a))

## [0.7.2](https://github.com/civil-labs/civil-os/compare/v0.7.1...v0.7.2) (2026-11-30)


### Features

* address bounds, etags and reference IDs on reads ([#100](https://github.com/civil-labs/civil-os/issues/100)) ([d81cbd3](https://github.com/civil-labs/civil-os/commit/d81cbd394f99dd1802c8b0df956a95a3fcf6886c))
* change, retire and void addresses ([#103](https://github.com/civil-labs/civil-os/issues/103)) ([d661550](https://github.com/civil-labs/civil-os/commit/d661550b466af5e0ef8d71950449a8ef3f26eeed))
* create and correct addresses ([#102](https://github.com/civil-labs/civil-os/issues/102)) ([62092b5](https://github.com/civil-labs/civil-os/commit/62092b5e5f1ba1fccf27eb480ba7c8f1badd6fd5))
* keep system_updated_at current on the lookup tables ([#116](https://github.com/civil-labs/civil-os/issues/116)) ([f835c50](https://github.com/civil-labs/civil-os/commit/f835c506f4e8086c209c494c86e827690f56a034))
* move and remove address boundaries ([#104](https://github.com/civil-labs/civil-os/issues/104)) ([c3ce103](https://github.com/civil-labs/civil-os/commit/c3ce1030d13bd5e6f49c8638e14f909f84810371))
* read countries and administrative areas, and check an address's area country ([#113](https://github.com/civil-labs/civil-os/issues/113)) ([110f4fb](https://github.com/civil-labs/civil-os/commit/110f4fb948e4d11f84366e23d7ce936c7d21b45a))
* unique country codes, area countries and country names in the schema ([#112](https://github.com/civil-labs/civil-os/issues/112)) ([8a04acb](https://github.com/civil-labs/civil-os/commit/8a04acb74704b28fba97b916f942f307a1827ebf))

## [0.7.1](https://github.com/civil-labs/civil-os/compare/v0.7.0...v0.7.1) (2026-11-26)


### Features

* improvement qualities lookup and improvement read fixtures ([#93](https://github.com/civil-labs/civil-os/issues/93)) ([f18ebfc](https://github.com/civil-labs/civil-os/commit/f18ebfcf82ebf0f6bfc937b66c89f2a75be95af5))
* read improvements by ID ([#95](https://github.com/civil-labs/civil-os/issues/95)) ([98a49af](https://github.com/civil-labs/civil-os/commit/98a49afc92ea653eb9f48438c28e3f6f2391532c))
* read improvements by party ([#96](https://github.com/civil-labs/civil-os/issues/96)) ([8c822f3](https://github.com/civil-labs/civil-os/commit/8c822f3521a21c48f69d60cc1209bfe8b3396f40))

## [0.7.0](https://github.com/civil-labs/civil-os/compare/v0.6.0...v0.7.0) (2026-11-24)


### ⚠ BREAKING CHANGES

* full and half bathrooms ([#88](https://github.com/civil-labs/civil-os/issues/88))

### Features

* full and half bathrooms ([#88](https://github.com/civil-labs/civil-os/issues/88)) ([13ca068](https://github.com/civil-labs/civil-os/commit/13ca0681bab681e5fd8a039c2fba91894682c799))

## [0.6.0](https://github.com/civil-labs/civil-os/compare/v0.5.1...v0.6.0) (2026-11-22)


### ⚠ BREAKING CHANGES

* `NeighborhoodService` is now `NeighborhoodsService`, and `ValuationService` is now `ValuationsService`, in the same packages with the same RPCs and messages. Generated clients change name. The mesh services between the gateway and its backends are renamed too: deploy the gateway, database reader and database writer of this release together. A mixed rollout fails every mesh call with `Unimplemented` until all three are updated.
* `GetParcelsByAddressId` and `GetParcelsByPartyId` moved to `ParcelsService`, `GetImprovementsByAddressId` to `ImprovementsService`, and `GetPartiesByAddressId` to `PartiesService`, with their request, response and result messages. Names and fields are unchanged. Call them on the new service, and import the messages from its package.
* Paginated responses no longer wrap results in edges. Read `response.transfers` (or `parcels`, `improvements`, `parties`) instead of `response.edges[].node`, and keep paging with `page_info.end_cursor`. Per-result cursors are gone.

### Features

* move reverse lookups to the service of what they return ([646b777](https://github.com/civil-labs/civil-os/commit/646b7770edb51011889e92927d1f7c14e4809b36))
* name services by their plural domain ([8f16227](https://github.com/civil-labs/civil-os/commit/8f1622791c80d19cd7750b18917e004bcfefada6))
* return paginated results without edges ([2fbb32a](https://github.com/civil-labs/civil-os/commit/2fbb32aa900014be3a88105cd960ea99b05b9b57))

## [0.5.1](https://github.com/civil-labs/civil-os/compare/v0.5.0...v0.5.1) (2026-11-20)


### Features

* search parcels by address ([#69](https://github.com/civil-labs/civil-os/issues/69)) ([2e4a27d](https://github.com/civil-labs/civil-os/commit/2e4a27d57aa0bd48a6df7fd6604a8665347d0c31))
* trigram index for address search ([#64](https://github.com/civil-labs/civil-os/issues/64)) ([2193c2b](https://github.com/civil-labs/civil-os/commit/2193c2bd46398dd40c541b65dc0e195d76cce426))

## [0.5.0](https://github.com/civil-labs/civil-os/compare/v0.4.0...v0.5.0) (2026-11-18)


### ⚠ BREAKING CHANGES

* rename the neighborhood definitions map to neighborhood_definitions ([#53](https://github.com/civil-labs/civil-os/issues/53))

### Bug Fixes

* rename the neighborhood definitions map to neighborhood_definitions ([#53](https://github.com/civil-labs/civil-os/issues/53)) ([ad51c3b](https://github.com/civil-labs/civil-os/commit/ad51c3b2adbbb6fdb742e11ff16cffd5a54c64cb))

## [0.4.0](https://github.com/civil-labs/civil-os/compare/v0.3.0...v0.4.0) (2026-11-18)


### ⚠ BREAKING CHANGES

* return neighborhood definitions and their neighborhoods ([#52](https://github.com/civil-labs/civil-os/issues/52))

### Features

* parcel extents and transfers by party ([#49](https://github.com/civil-labs/civil-os/issues/49)) ([716979f](https://github.com/civil-labs/civil-os/commit/716979fef39aee9ea3f0e3eacff9f686c4edffca))
* public addresses and parties read API ([#48](https://github.com/civil-labs/civil-os/issues/48)) ([45b030c](https://github.com/civil-labs/civil-os/commit/45b030c7d581d557ef90dddbf19da51ff1f1d0cf))


### Bug Fixes

* resolve addresses and owners at the legal time and hide voided records ([#46](https://github.com/civil-labs/civil-os/issues/46)) ([042d9ff](https://github.com/civil-labs/civil-os/commit/042d9fff883cc971073b4d053b6903a929a31add))
* return neighborhood definitions and their neighborhoods ([#52](https://github.com/civil-labs/civil-os/issues/52)) ([373807e](https://github.com/civil-labs/civil-os/commit/373807e76a593137d0ee96c9839c69c84369b988))

## [0.3.0](https://github.com/civil-labs/civil-os/compare/v0.2.2...v0.3.0) (2026-11-15)


### ⚠ BREAKING CHANGES

* remove the unserved SalesService and TileService ([#21](https://github.com/civil-labs/civil-os/issues/21))

### Features

* public real property transfers API with cursor pagination ([#24](https://github.com/civil-labs/civil-os/issues/24)) ([75e2a69](https://github.com/civil-labs/civil-os/commit/75e2a6949870f3213f6cfabcc58974dbe990dbea))
* remove the unserved SalesService and TileService ([#21](https://github.com/civil-labs/civil-os/issues/21)) ([5a23dfd](https://github.com/civil-labs/civil-os/commit/5a23dfd7ae81678e2700a371c1375d82b9c132a6))
* serve real property transfers from the database reader ([#23](https://github.com/civil-labs/civil-os/issues/23)) ([dacc0bd](https://github.com/civil-labs/civil-os/commit/dacc0bd3b0b764d5663de87267dcaabd57820e82))

## [0.2.2](https://github.com/civil-labs/civil-os/compare/v0.2.1...v0.2.2) (2026-11-14)


### Bug Fixes

* **ci:** no :latest tag, exact Node/npm pins, stricter breaking-change bypass ([#14](https://github.com/civil-labs/civil-os/issues/14)) ([7b77248](https://github.com/civil-labs/civil-os/commit/7b77248dfda95cbbbeb78a3d78881505e1d64d54))

## [0.2.1](https://github.com/civil-labs/civil-os/compare/v0.2.0...v0.2.1) (2026-11-14)


### Features

* docs, agent guardrails and mise stack tasks ([#11](https://github.com/civil-labs/civil-os/issues/11)) ([1cd6430](https://github.com/civil-labs/civil-os/commit/1cd6430f3be4139aeb5dbe9f7dabe76ad3a91c90))
* **public-api:** publish the public API as @civil-labs/civil-os-api ([#10](https://github.com/civil-labs/civil-os/issues/10)) ([5e773c1](https://github.com/civil-labs/civil-os/commit/5e773c1e2bfdde87fc4788c42570a6333511a68e))

## 0.2.0 (2026-11-14)


### ⚠ BREAKING CHANGES

* CIVIL_OS_ env var contract, slog log levels, fail-fast auth ([#4](https://github.com/civil-labs/civil-os/issues/4))
* mesh read/write split and working database-writer ([#3](https://github.com/civil-labs/civil-os/issues/3))

### Features

* CIVIL_OS_ env var contract, slog log levels, fail-fast auth ([#4](https://github.com/civil-labs/civil-os/issues/4)) ([fda70d6](https://github.com/civil-labs/civil-os/commit/fda70d61949a8c10951596ec3d376ddfad3b7191))
* docker compose quickstart ([#7](https://github.com/civil-labs/civil-os/issues/7)) ([344e3a6](https://github.com/civil-labs/civil-os/commit/344e3a68febc463f4e01494f16eb7a3486cfcd92))
* mesh read/write split and working database-writer ([#3](https://github.com/civil-labs/civil-os/issues/3)) ([ea17247](https://github.com/civil-labs/civil-os/commit/ea1724757a4be25985249a66e9258cb18651b521))
