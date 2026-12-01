# Resolution Compatibility Fixtures

`alert-resolution-legacy.json` is the pre-`ai-change/v1` LEVEE client shape. It is a compatibility fixture, not a second contract version.

The authoritative v1 schemas and the official successful `ChangeResolution` example live in `internal/proto/contracts/ai-change/v1/`, pinned to the LEVEE source commit and SHA-256 values documented in `SOURCE.md` there.

The legacy fixture must normalize to `partially_completed`, `verification=unknown`, `alert_resolution=unknown`, `audit.verified=false`, and `learning_eligible=false`. Its purpose is to keep old clients from receiving 404 without allowing an unverified self-report to become learning evidence.
