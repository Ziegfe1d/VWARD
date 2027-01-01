# Vendor Normal regression fixture provenance

Status: **BLOCKED (historical-source integration)**. No upstream list bytes are stored in this repository by this change; no external source is queried by these tests.

## Historic Normal snapshot (not the generated workload)

The historical source is identified by the VWARD 1.0.8 [pinned source and digest](https://github.com/Ziegfe1d/VWARD/blob/c5e1f67042d01f0d00c05b3e9673d0cb3a259466/ads_policy.go) and [vendor assertions](https://github.com/Ziegfe1d/VWARD/blob/c5e1f67042d01f0d00c05b3e9673d0cb3a259466/ads_vendor_test.go):

- Source: `hagezi/dns-blocklists`, commit `94496b9731cb83671295f2903556b3d98c503370`, path `wildcard/multi-onlydomains.txt`.
- SHA256 declared in that historical source: `8bb461808b98ba4b375adb20d14e52792301766b0e29b7fc1bd96ab8294cca7d`.
- Historical assertions: 196097 parsed domains, seven excluded Honor-zone entries, profile-specific blocks, cross-vendor isolation and exact exceptions.

The source bytes, exact file size and redistribution rights have not been independently established in this task. Do not copy the list into the repository or represent the historical check as passed. If an independently authorized, exactly matching local fixture is supplied, set `VWARD_ADS_HISTORIC_NORMAL_FIXTURE` to its path for `go test . -run '^TestADSRequestedVendorPinnedRules$' -count=1 -v`. The test verifies the fixed digest against the bytes read by the parser, and retains the original assertions. A missing opt-in path emits an explicit BLOCKED skip. A supplied but unreadable, malformed or digest-mismatched file fails the test.

## Self-contained regression

`TestADSRequestedVendorSyntheticRules` independently creates a temporary Go-generated workload. Its 196097 unique entries exercise the historical workload cardinality, seven synthetic Honor-zone entries exercise exclusion, two existing assertion subjects test isolated exceptions, and the remaining filler names are under `.invalid`. This regression exercises the shared real parser and profile rules without a network dependency. It is not a reconstruction, proof of content, or substitute for the historical snapshot's integration gate.

The lab CI prints both tests with `-v` so their independent statuses are visible. The current production pinned Pro integration test `TestADSTypeProfileSharedProStress` and production ADS source are unchanged.
