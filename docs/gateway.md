# Local OpenAI & Anthropic compatible gateway

`musechat serve` exposes your signed-in Muse account on loopback (`127.0.0.1:11435`) with a bearer key: set it via `MUSE_API_KEY` or `--api-key-file` (preferred; `--api-key` is visible in shell history and the process list), or let musechat generate and print one. It forwards requests to Muse (or the proxy you configure) using your session; there is no relay server.

| Endpoint | Purpose |
| --- | --- |
| `POST /v1/chat/completions` | OpenAI Chat Completions, streaming and non-streaming |
| `POST /v1/responses` | OpenAI Responses API |
| `POST /v1/messages` | Anthropic Messages API, streaming and non-streaming |
| `POST /v1/messages/count_tokens` | Anthropic token-count estimate; mirrors `/v1/messages` validation and adds the emulation preamble when active |
| `GET /v1/models` | Model aliases (`muse`, `muse-latest`, `muse-default`) |
| `GET /v1/models/{id}` | One model object (`404` for unknown models) |
| `GET /healthz` | Liveness probe (no bearer key needed) |
| `GET /metrics` | Prometheus metrics (bearer key required) |

- **Streaming & sessions:** replies stream as SSE increments arrive. Pass `X-Muse-Session` to keep separate client conversations; without it each request is stateless.
- **Concurrency:** one Muse chat runs at a time per account. With `--rotate` and multiple saved accounts, different accounts serve requests concurrently and failed/expired accounts cool down. `--queue-wait` bounds how long a request waits for a free slot before `429`.
- **Strict compatibility:** requests using unsupported fields get a clear `400 invalid_request_error` instead of being silently dropped. These include tools/functions without emulation, image/multimodal parts, `n > 1`, non-text `response_format`, stop sequences, assistant `tool_calls`/`function_call`, and trailing non-user messages. Sampling fields such as `temperature` and `max_tokens` are accepted and ignored.
- **Error shapes:** Anthropic routes use Anthropic's error envelope, wrong methods return a route-aware JSON `405` with `Allow`, and requested model names are echoed back so client SDKs work (the Muse account model is unchanged).
- **Opt-in tool-calling emulation:** `--emulate-tools` (or `serve_emulate_tools = true`) lets Chat Completions, Responses and Anthropic requests declare tools; it is off by default, where the strict `400`s above apply. Details are in [docs/ARCHITECTURE.md](ARCHITECTURE.md#tool-calling-emulation).
  - **Activation:** the prompt-level `TOOLCALL:` protocol activates only when tools are declared and `tool_choice` is not `"none"`; tool definitions and the conversation are then serialized into one plain-text prompt. With `tool_choice: "none"`, replies are not parsed for calls and stream live as text.
  - **Calls:** one call per reply, never executed server-side; only a whole or final `TOOLCALL:` naming a declared tool becomes a native tool call, while unknown or malformed replies stay plain text. `tool_choice: "required"` or a named tool with no valid call returns `502 tool_call_required` (or an SSE error event).
  - **Limits and streaming:** up to 64 tools, 64 KiB of tool definitions and 32 KiB per tool result; transcript text is indented and `TOOLCALL:` escaped to blunt prompt spoofing. Emulated replies are buffer-then-emitted with an early SSE `: keepalive`. Clients resend the full conversation each turn; when reusing `X-Muse-Session`, send only the new turn to avoid duplication.
- **Usage:** token counts are deterministic estimates, because Muse does not report token usage on this transport.

```sh
musechat serve --rotate --queue-wait 30
curl -sS http://127.0.0.1:11435/v1/chat/completions \
  -H "Authorization: Bearer $MUSE_API_KEY" -H "Content-Type: application/json" \
  -d '{"model":"muse","messages":[{"role":"user","content":"hello"}]}'

# Anthropic SDKs: export ANTHROPIC_BASE_URL=http://127.0.0.1:11435 and ANTHROPIC_API_KEY=$MUSE_API_KEY
```

`--addr`, `--insecure-bind-any` and the rest are in `musechat help serve`. `serve` binds loopback by default; `--insecure-bind-any` lets `serve` bind beyond loopback and lifts its Host (DNS-rebinding) check. `mcp --http` always binds loopback: it rejects non-loopback hosts, and `--insecure-bind-any` there only lifts the Host check. Origin stays loopback-only, and both commands print a warning to stderr when the flag is used. Pass secrets with `--api-key-file` / `MUSE_API_KEY` and `--cookie-stdin` rather than `--api-key` / `--cookie`: argv is visible to other local users via `ps`.
