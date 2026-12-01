# Custom model providers are admin endpoints beside the closed table

`internal/account/providers` was a closed table on purpose
(`2026-10-29-model-providers-logins-and-the-keeper.md`): a provider outside
it has no egress domain, no probe and no native mapping. A self-hosted
OpenAI-compatible server (Ollama, vLLM, llama.cpp) is none of the table's
seventeen, and every instance's is different. So the table stays, and an
instance admin adds endpoints beside it, each carrying what the table's
entries are given by hand.

**What one is.** `providers.CustomProvider`: an id (`custom-<slug>`, so it
never meets a table id or a harness's own — opencode's models.dev and omp's
catalog both know an `ollama`), a name, a base URL (the OpenAI-compatible
root `/models` hangs off) and whether a credential must carry a key. Stored
as one instance setting (`providers.custom`, owner `""`), no table, no
migration; `confstore` hands the list to the registry at boot
(`LoadCustomProviders`) and on every change, and `providers.Get/All/For`
read the table and then the custom list. The importers do not: a CLI's file
never creates a custom provider's credential.

**Admin only.** The engine itself calls a custom provider's base URL (its
model list, its credentials' tests). Who may name one decides what the
engine reaches, so `/api/custom-providers` is `instance:admin`; everyone
sees them in `/api/providers` and adds credentials for them as for any
provider. A keyless endpoint's credential has no key: it still exists,
because it is what a harness integration references.

**Harnesses: opencode and omp only.** They are the two that take an
arbitrary OpenAI-compatible base URL (read in their pinned sources):
- opencode 1.17.8: a `provider` entry in `opencode.json` on
  `@ai-sdk/openai-compatible`, which it bundles (nothing fetched at
  runtime). It routes only to models the entry lists; its key, if any, is
  the provider's auth.json entry like every other.
- omp 18.13.1: `~/.omp/agent/models.yml` (`models-config-schema-bundle.ts`):
  `baseUrl`, `api: openai-completions`, the models, and `apiKey` naming the
  provider.env variable (`APO_PROVIDER_<SLUG>_API_KEY`) — omp resolves a
  set variable's name to its value, so the key never lands in the file — or
  `auth: none`. Written every provision, empty when there are none, so a
  removed provider leaves no entry. JSON after a comment line: JSON is YAML.

codex and claude-code are not mapped. The assistant's pods write no harness
config and get no raw egress, so they do not offer custom models
(`cmd/apothecaryd/assistant.go`).

**Models come from `/models`, live.** No catalog knows a self-hosted
server. The picker and the model check ask the endpoint (engine-side, with
the credential's key); Prepare asks again and writes what it serves now
into the harness config. An endpoint the engine cannot reach is written
with no models — the preflight already said so — rather than failing a run
that may not use it. The preflight probe is the same list: a refused key
or a flow model the endpoint does not serve rejects, an unreachable one is
unverified. No context window or tool-call metadata is declared: the
harnesses' defaults apply.

**Egress.** On ports 80/443 the gateway reads SNI/Host, so the URL's host
(a name, or an IPv4 address the gateway already accepts as a domain)
joins the allowed domains. On any other port the gateway sees no name, so
the host must be an IPv4 address, and it is opened as exactly that
`ip:port`: a new `allowed_endpoints` field of the policy file, rendered as
an nft concatenation (`ip daddr . tcp dport { 192.168.1.50 . 11434 }`)
after the protected-destination drop, so the cluster's own ranges stay
shut. A name off 80/443 is refused: an address resolved engine-side need
not be the one a workspace reaches. The existing escape hatches were too
wide — a CIDR opens every port of the host, a port opens it everywhere.

**Tests that hold it.** `providers/TestCustomProviderValidate`,
`TestCustomProviderEgress`, `TestCustomProvidersInRegistry`;
`confstore/TestCustomProviderLifecycle`; `kinds/TestCustomProviderModels`,
`TestCustomProviderCheckAuth`, `TestCustomProviderInTheWorkspace` (an
httptest OpenAI-compatible server; nothing in the workspace holds a key it
should not); `integrations/TestCustomProviderEgressReachesTheResolution`;
`gateway/TestRenderNFTAllowedEndpoints`; `httpapi/TestCustomProvidersAPI`
(admin only, 409 while a credential uses it); the CPUI's
`CustomProviders.test.ts`, `CustomProviderForm.test.ts`.
