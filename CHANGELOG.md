# Changelog

All notable changes to this project will be documented in this file.

## [Unreleased]

## [0.2.1] - 2026-12-23

### Security
- Build the image with Go 1.27.5 and current base packages, and remove an unused program (`envoke`) from it that was built with a vulnerable Go release.

### Fixed
- When Hostinger answers `404` to a new record, say that the domain has no DNS zone at Hostinger instead of showing only the raw API error (#31).

### Changed
- Refresh the `hack/hostinger-dns-api.json` OpenAPI snapshot.
- Update the cert-manager libraries to `v1.22.0` and the Kubernetes libraries to `v0.38.0`. The requirements in the README do not change.

## [0.2.0] - 2026-12-15

### Security
- Bump Go toolchain to `go1.27.5` and `golang.org/x/net` to `v0.64.0` to resolve Go standard library and `x/net` CVEs (`GO-2026-7037`, `GO-2026-7038`, `GO-2026-7039`, `GO-2026-7049`, `GO-2026-7051`).

### Changed
- Migrate TXT record creation from deprecated `PUT /api/dns/v1/zones/{domain}` (`DNS_updateDNSRecordsV1`) to `POST /api/dns/v1/zones/{domain}/records` (`DNS_addDNSRecordV1`).
- Migrate single-value TXT record cleanup to `DELETE /api/dns/v1/zones/{domain}` with `filters[].content`, preserving sibling records and their existing TTL without rewriting the record set.
- Handle `404 Not Found` (idempotent cleanup) and `409 Conflict` (disabled sibling value in hPanel) responses from the updated Hostinger DNS delete API.
- Update `internal/hostinger/hostingertest` fake server and unit tests for the new single-record `POST` and `DELETE` (`content` filter) endpoints.
- Refresh `hack/hostinger-dns-api.json` OpenAPI snapshot (closes #26).

## [0.1.8] - 2026-12-14

### Changed
- Update base images and `github.com/miekg/dns` to `v1.1.74`.

## [0.1.7] - 2026-12-07

### Changed
- Bump GitHub Actions and Kubernetes Go module dependencies.

## [0.1.6] - 2026-11-24

### Security
- Update OpenTelemetry dependencies to `v1.47.0` and bump base images.
