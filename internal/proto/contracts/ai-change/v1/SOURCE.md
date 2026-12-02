# Vendored AI Change Contract Source

- Upstream: `Levango7/Levee`, `contracts/ai-change/v1`
- Schema and example source commit: `7620fb39a875cf2a36f595ab9eb4c6772f63c1f0` (includes LEVEE PR #478)
- Contract version: `ai-change/v1` (`1.0.0-draft`)
- Vendored production schemas are byte-for-byte copies, pinned by SHA-256 tests in `internal/proto/alert_resolution_contract_test.go` and `internal/proto/change_proposal_contract_test.go`.
- `examples/change-resolution.json` carries the verified RFC 8785 digest `3ff1e8e1a83a66a79baeef49c5161e8015b34c9ee67f83a08c42dbcc619f24bf`; both repositories execute the same fixture and recompute it.
- `examples/change-proposal.json` carries the verified JCS `proposal_digest=a8c4f6db5dd3fc42b75ac8919553945d28e3397e1b8bae6e2b306432e03ce22e`; it is computed over the complete proposal and is not a wire field.

SHA-256 at the schema source commit:

```text
d86e17232ecae8591a8cbd15b66f28cfc93bd8be33d8b2dcc67ae16993e289ea  change-resolution.schema.json
178481963dada26d7cb8ce9b4577277098fb460a0cc2cf665f85181e81274430  common.schema.json
f50b3a37fb5e0cda5a4eff452a575bbbaa1c4961bada447425ea6be8ce304db7  error-response.schema.json
5d822382c12a81b9b791a6c91033efa09c019c4c6c0951c0ef86283d73d6d5de  examples/change-resolution.json
5d77f4b05d2aa25a2ec4af8e864361c950d80884f86f7d6954552a012ae8f219  change-proposal.schema.json
2b6eb175856c7ff57be0d90a05c00c6892fc0c7b71a1e8b85d7fcd33c0d41769  examples/change-proposal.json
```

The Go structs are decoding/persistence conveniences, not a second contract definition. The embedded upstream JSON Schema is authoritative for required fields, unknown fields, bounds and enums; semantic checks and RFC 8785 digest verification are applied after schema validation.
