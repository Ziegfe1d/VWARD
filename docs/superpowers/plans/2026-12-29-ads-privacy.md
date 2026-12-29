# ADS privacy and precision Implementation Plan
> **For agentic workers:** Implement task by task; TDD; validate lifecycle before release.
**Goal:** Improve filtering and privacy without extra services.
**Architecture:** Reuse the stock dnsproxy fallback config and shared immutable policy. Pinned single list; bounded exact local rules; no new routes.
**Tech stack:** Go, pinned dnsproxy, miekg/dns, HaGeZi.
**Spec:** docs/superpowers/specs/2026-12-29-ads-privacy.md
- [ ] Verify and test primary/fallback behavior, including NXDOMAIN, SERVFAIL, local blocks and recovery.
- [ ] Test alias and selective telemetry rule handling, then implement.
- [ ] Verify Pro snapshot and migration; test exact allow/block rules and malformed config.
- [ ] Full existing Go/race/vet/test, shell fixtures, realistic memory and DNS load. Keep physical 1.0.10 untouched.
