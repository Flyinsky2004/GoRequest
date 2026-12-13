# DB-IP IP to Country Lite (2026-11)

This directory publishes the unmodified DB-IP “IP to Country Lite” database for
the 2026-11 monthly release, together with its original gzip copy. GoRequest
downloads the `.gz` file and verifies both layers (gzip and the decompressed
`.mmdb`) before installing the local copy.

- Version: 2026-11
- Source: <https://db-ip.com/db/download/ip-to-country-lite>
- Attribution: IP Geolocation by [DB-IP](https://db-ip.com/)
- License: [Creative Commons Attribution 4.0 International (CC BY 4.0)](https://creativecommons.org/licenses/by/4.0/)

The files are redistributed byte-for-byte as published by DB-IP. The data has
not been modified, re-encoded, or subset.

## Files and checksums

| File | Bytes | SHA-256 |
| --- | --- | --- |
| `dbip-country-lite-2026-11.mmdb` | 8,515,063 | `145ce5dfb812d8de28547e6289bb5c5f8b3df2f1dea21d324d5b575e0431311f` |
| `dbip-country-lite-2026-11.mmdb.gz` | 4,205,904 | `75fe430010f6d38a8c4331c202bf0df6ce3221a6e6d823b9e5a6d951e4cf9758` |

`gzip -dc dbip-country-lite-2026-11.mmdb.gz` produces exactly the
`dbip-country-lite-2026-11.mmdb` bytes listed above, so both files carry the
same uncompressed SHA-256.

## Fields used

GoRequest only reads country and continent data:

- `country.iso_code` — ISO 3166-1 alpha-2 country code
- `country.names` — localized country names (for example `en`, `zh-CN`)
- `continent.code` — continent code
- `continent.names` — localized continent names

## Accuracy and limitations

- Country and continent resolution only: there is no city, region, postal code,
  coordinates, ISP, or connection-type data in this edition.
- The lite edition is a monthly snapshot of IP-to-country assignments. Address
  blocks move between networks and countries, so a lookup reflects the snapshot
  rather than the current routing state.
- Some addresses are absent from the database. Country-level geolocation is an
  approximation even for matched addresses; it must not be used for access
  control, fraud decisions, or other high-impact purposes.
- The database contains no data about the local machine; queries are answered
  from these bytes entirely offline.
